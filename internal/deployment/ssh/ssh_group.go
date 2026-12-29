package ssh

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopware/shopware-cli/internal/archiver"
	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/shop"
)

type sshHost struct {
	name    string
	backend *SSH
}

type sshGroup struct {
	hosts       []sshHost
	migration   int
	parallelism int
}

var (
	_ deployment.Backend              = (*sshGroup)(nil)
	_ deployment.CandidateProvider    = (*sshGroup)(nil)
	_ deployment.DeploymentActivator  = (*sshGroup)(nil)
	_ deployment.DeploymentLogs       = (*sshGroup)(nil)
	_ deployment.LogReferenceProvider = (*sshGroup)(nil)
	_ deployment.RolloutHistory       = (*sshGroup)(nil)
	_ deployment.PreflightProvider    = (*sshGroup)(nil)
)

func newSSHGroup(hosts []sshHost, migrationHost string, parallelism int) (*sshGroup, error) {
	if len(hosts) == 0 || parallelism < 0 {
		return nil, errors.New("cannot create SSH group: hosts and nonnegative parallelism are required")
	}
	if parallelism == 0 {
		parallelism = 2
	}
	g := &sshGroup{hosts: slices.Clone(hosts), migration: -1, parallelism: parallelism}
	slices.SortFunc(g.hosts, func(a, b sshHost) int { return strings.Compare(a.name, b.name) })
	for i, host := range g.hosts {
		if host.name == "" || host.backend == nil || (i > 0 && g.hosts[i-1].name == host.name) {
			return nil, errors.New("cannot create SSH group: host names must be unique and nonempty and each host needs a backend")
		}
		if host.name == migrationHost {
			g.migration = i
		}
	}
	if g.migration < 0 {
		return nil, fmt.Errorf("cannot use SSH migration host %q: host is not a group member", migrationHost)
	}
	return g, nil
}

func (g *sshGroup) Type() string { return executor.TypeSSH }

func (g *sshGroup) CreateDeployment(ctx context.Context, options deployment.CreateOptions) (deployment.Deployment, error) {
	return g.hosts[g.migration].backend.CreateDeployment(ctx, options)
}

func (g *sshGroup) RolloutCandidates(ctx context.Context) ([]deployment.Candidate, error) {
	return g.hosts[g.migration].backend.RolloutCandidates(ctx)
}

func (g *sshGroup) WriteDeploymentLogs(ctx context.Context, artifact deployment.Deployment, output io.Writer) error {
	return g.hosts[g.migration].backend.WriteDeploymentLogs(ctx, artifact, output)
}

// parallel waits for every worker before returning; all opened sessions remain
// owned by the coordinator even when a different worker fails.
func (g *sshGroup) parallel(ctx context.Context, run func(int) error) error {
	var wg sync.WaitGroup
	parallelism := g.parallelism
	if parallelism <= 0 {
		parallelism = 2
	}
	limit := make(chan struct{}, parallelism)
	errs := make([]error, len(g.hosts))
	for i := range g.hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case limit <- struct{}{}:
				defer func() { <-limit }()
			case <-ctx.Done():
				errs[i] = fmt.Errorf("host %s: operation cancelled; state unknown: %w", g.hosts[i].name, ctx.Err())
				return
			}
			if err := run(i); err != nil {
				errs[i] = fmt.Errorf("host %s: %w", g.hosts[i].name, err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func newestTime(a, b *time.Time) int {
	if a == nil {
		if b == nil {
			return 0
		}
		return 1
	}
	if b == nil {
		return -1
	}
	return b.Compare(*a)
}

func (g *sshGroup) ListRollouts(ctx context.Context) ([]deployment.Rollout, error) {
	rows := make([][]deployment.Rollout, len(g.hosts))
	err := g.parallel(ctx, func(i int) error {
		var err error
		rows[i], err = g.hosts[i].backend.ListRollouts(ctx)
		if err != nil {
			return fmt.Errorf("unavailable; deployment state unknown: %w", err)
		}
		return nil
	})
	var result []deployment.Rollout
	for i, hostRows := range rows {
		for _, row := range hostRows {
			row.Host = g.hosts[i].name
			result = append(result, row)
		}
	}
	slices.SortFunc(result, func(a, b deployment.Rollout) int {
		if order := newestTime(a.DeployedAt, b.DeployedAt); order != 0 {
			return order
		}
		if order := strings.Compare(a.Host, b.Host); order != 0 {
			return order
		}
		return strings.Compare(a.Reference, b.Reference)
	})
	return result, err
}

func (g *sshGroup) rollbackCandidates(ctx context.Context) ([]sshCandidate, error) {
	rows := make([][]sshCandidate, len(g.hosts))
	if err := g.parallel(ctx, func(i int) error {
		var err error
		rows[i], err = g.hosts[i].backend.rollbackCandidates(ctx)
		return err
	}); err != nil {
		return nil, err
	}
	var result []sshCandidate
	for _, candidate := range rows[g.migration] {
		present := true
		for _, hostRows := range rows {
			index := slices.IndexFunc(hostRows, func(other sshCandidate) bool {
				return other.Deployment.Reference == candidate.Deployment.Reference &&
					other.SHA256 != "" && other.SHA256 == candidate.SHA256
			})
			if index < 0 {
				present = false
				break
			}
			candidate.Active = candidate.Active && hostRows[index].Active
		}
		if present {
			result = append(result, candidate)
		}
	}
	// The migration host supplies stable release creation dates.
	slices.SortFunc(result, func(a, b sshCandidate) int {
		if order := newestTime(a.CreatedAt, b.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.Deployment.Reference, b.Deployment.Reference)
	})
	return result, nil
}

func (g *sshGroup) RollbackCandidates(ctx context.Context) ([]deployment.Candidate, error) {
	rows, err := g.rollbackCandidates(ctx)
	result := make([]deployment.Candidate, len(rows))
	for i := range rows {
		result[i] = rows[i].Candidate
	}
	return result, err
}

func (g *sshGroup) ActivateDeployment(ctx context.Context, artifact deployment.Deployment, output io.Writer) (deployment.Rollout, error) {
	if !sshReleaseNamePattern.MatchString(artifact.Reference) {
		return deployment.Rollout{}, fmt.Errorf("invalid retained deployment name %q", artifact.Reference)
	}
	rows, err := g.rollbackCandidates(ctx)
	if err != nil {
		return deployment.Rollout{}, err
	}
	for _, row := range rows {
		if row.Deployment.Reference == artifact.Reference {
			return g.coordinate(ctx, artifact, sshRolloutInput{
				Action: sshDeploymentActivate, Release: artifact.Reference, SHA256: row.SHA256,
			}, nil, output)
		}
	}
	return deployment.Rollout{}, errors.New("deployment is not retained with the same checksum on every SSH host")
}

func (g *sshGroup) RolloutDeployment(ctx context.Context, artifact deployment.Deployment, output io.Writer) (result deployment.Rollout, err error) {
	if artifact.Reference == "" {
		return result, errors.New("deployment archive reference must not be empty")
	}
	release, err := sshDeploymentReleaseName(artifact.Reference)
	if err != nil {
		return result, err
	}
	archive := resolveDeploymentArchive(g.hosts[g.migration].backend.root, artifact.Reference)
	archivePath, err := filepath.Abs(archive)
	if err != nil {
		return result, err
	}
	source, err := os.Open(archivePath)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	info, err := source.Stat()
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, errors.New("deployment archive must be a regular file")
	}
	if err := g.requireInitialized(ctx); err != nil {
		return result, err
	}
	// Snapshot once: concurrent uploads must use exactly the validated bytes,
	// even if the original local archive is replaced or modified during rollout.
	snapshot, err := os.CreateTemp("", "shopware-cohort-*.tar.gz")
	if err != nil {
		return result, err
	}
	defer func() {
		err = errors.Join(err, snapshot.Close(), os.Remove(snapshot.Name()))
	}()
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(snapshot, hash), archiver.ContextReader(ctx, source)); err != nil {
		return result, fmt.Errorf("read deployment archive: %w", err)
	}
	size, err := snapshot.Seek(0, io.SeekCurrent)
	if err != nil {
		return result, err
	}
	return g.coordinate(ctx, artifact, sshRolloutInput{
		Action: sshDeploymentRollout, Release: release, Archive: archivePath, SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size,
	}, snapshot, output)
}

func (g *sshGroup) coordinate(
	ctx context.Context,
	artifact deployment.Deployment,
	base sshRolloutInput,
	archive *os.File,
	output io.Writer,
) (result deployment.Rollout, err error) {
	if output == nil {
		output = io.Discard
	}
	output = &synchronizedWriter{output: output}
	base.Coordinated = true
	base.Reference = time.Now().UTC().Format("20060102T150405Z") + "-" + rand.Text()
	base.Deployment = artifact.Reference
	sessions := make([]*sshDeploymentSession, len(g.hosts))
	statuses := make([]string, len(g.hosts))
	for i := range statuses {
		statuses[i] = "not activated"
	}
	defer func() {
		// Signal EOF to every host before waiting so healthy peers release
		// their locks concurrently even if one session exits slowly.
		for _, session := range sessions {
			if session != nil {
				session.beginClose()
			}
		}
		for i, session := range sessions {
			if session != nil {
				if closeErr := session.close(); closeErr != nil {
					err = errors.Join(err, fmt.Errorf("host %s session: %w", g.hosts[i].name, closeErr))
				}
			}
		}
		if err != nil {
			var summary []string
			for i, status := range statuses {
				summary = append(summary, g.hosts[i].name+"="+status)
			}
			err = fmt.Errorf("SSH cohort %s incomplete (%s); inspect host state before retrying; no automatic rollback: %w", base.Reference, strings.Join(summary, ", "), err)
			result = deployment.Rollout{}
		}
	}()
	err = g.stageSessions(ctx, base, archive, output, sessions, statuses)
	if err != nil {
		return result, err
	}
	if err = g.prepareSessions(ctx, sessions, statuses); err != nil {
		return result, err
	}
	changed, err := g.activateSessions(ctx, sessions, statuses)
	if err != nil {
		return result, err
	}
	if !changed {
		return sessions[g.migration].result, nil
	}
	deployedAt := sessions[g.migration].result.DeployedAt
	if deployedAt == nil {
		for _, session := range sessions {
			if session != nil && !session.unchanged && session.result.DeployedAt != nil {
				deployedAt = session.result.DeployedAt
				break
			}
		}
	}
	if deployedAt == nil {
		now := time.Now().UTC()
		deployedAt = &now
	}
	return deployment.Rollout{Reference: base.Reference, Deployment: artifact, Active: true, DeployedAt: deployedAt}, nil
}

func (g *sshGroup) stageSessions(
	ctx context.Context,
	base sshRolloutInput,
	archive *os.File,
	output io.Writer,
	sessions []*sshDeploymentSession,
	statuses []string,
) error {
	return g.parallel(ctx, func(i int) error {
		host := g.hosts[i]
		input := base
		input.Follower = i != g.migration
		var err error
		if input.Root, err = host.backend.deploymentRoot(); err != nil {
			return err
		}
		input.Current = host.backend.activeLinkName()
		if input.Cachetool, err = host.backend.cachetoolInput(); err != nil {
			return err
		}
		input.ProbePHPHost = input.Cachetool == nil
		var config *shop.EnvironmentSSHConfig
		if host.backend.env != nil {
			config = host.backend.env.SSH
		}
		if input.SharedFiles, input.SharedDirectories, err = config.SharedPaths(); err != nil {
			return err
		}
		session, err := host.backend.openDeploymentSession(ctx, input, &hostWriter{output: output, name: host.name}, false)
		if err != nil {
			statuses[i] = "failed staging; state unknown"
			return err
		}
		sessions[i] = session
		var reader io.Reader
		if archive != nil {
			reader = io.NewSectionReader(archive, 0, input.Size)
		}
		if err := session.stage(ctx, reader); err != nil {
			statuses[i] = "failed staging; not activated"
			return err
		}
		if session.unchanged {
			statuses[i] = "unchanged"
		}
		return nil
	})
}

func (g *sshGroup) prepareSessions(ctx context.Context, sessions []*sshDeploymentSession, statuses []string) error {
	// Global work is authorized only after every member is safely staged.
	if err := sessions[g.migration].prepare(ctx); err != nil {
		statuses[g.migration] = "failed preparation; not activated"
		return fmt.Errorf("migration host %s: %w", g.hosts[g.migration].name, err)
	}
	if err := g.parallel(ctx, func(i int) error {
		if i == g.migration {
			return nil
		}
		if err := sessions[i].prepare(ctx); err != nil {
			statuses[i] = "failed preparation; not activated"
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	return nil
}

func (g *sshGroup) activateSessions(ctx context.Context, sessions []*sshDeploymentSession, statuses []string) (bool, error) {
	changed := false
	for i, session := range sessions {
		if session.unchanged {
			continue
		}
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		if err := session.activate(ctx); err != nil {
			statuses[i] = "failed activation; state unknown"
			return changed, fmt.Errorf("host %s activation: %w", g.hosts[i].name, err)
		}
		statuses[i] = "activated"
		changed = true
	}
	return changed, nil
}
