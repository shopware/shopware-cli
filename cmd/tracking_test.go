package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deprecation"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/internal/validation"
	"github.com/shopware/shopware-cli/internal/verifier"
)

// useTrackingTestRoot swaps rootCmd for a minimal tree containing
// `project console` and `extension build-me` and captures tracked events.
func useTrackingTestRoot(t *testing.T, rootName string) *[]map[string]string {
	t.Helper()

	originalRoot, originalTrack := rootCmd, trackEvent
	t.Cleanup(func() {
		rootCmd, trackEvent = originalRoot, originalTrack
	})

	rootCmd = &cobra.Command{Use: rootName}
	projectCmd := &cobra.Command{Use: "project"}
	projectCmd.AddCommand(&cobra.Command{
		Use:                "console",
		DisableFlagParsing: true,
		RunE:               func(*cobra.Command, []string) error { return nil },
	}, &cobra.Command{
		Use:  "create",
		RunE: func(*cobra.Command, []string) error { return nil },
	})
	extensionCmd := &cobra.Command{Use: "extension"}
	extensionCmd.AddCommand(&cobra.Command{
		Use:  "build-me",
		RunE: func(*cobra.Command, []string) error { return nil },
	})
	rootCmd.AddCommand(projectCmd, extensionCmd)

	events := &[]map[string]string{}
	trackEvent = func(_ context.Context, event string, tags map[string]string) {
		assert.Equal(t, tracking.EventCommand, event)
		*events = append(*events, tags)
	}

	return events
}

func TestTrackCommandExecution_NormalizesNameAcrossBinaryNames(t *testing.T) {
	tests := []struct {
		name string
		argv []string
	}{
		{name: "regular binary", argv: []string{"shopware-cli", "project", "console", "cache:clear"}},
		{name: "swx alias", argv: []string{"/usr/local/bin/swx", "cache:clear"}},
		{name: "swx default command", argv: []string{"swx"}},
		{name: "windows alias", argv: []string{`C:\tools\swx.exe`, "cache:clear"}},
		{name: "renamed binary", argv: []string{"custom-cli", "project", "console", "cache:clear"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Execute sets rootCmd.Use to the invoked binary name before tracking.
			events := useTrackingTestRoot(t, commandNameFromArgs(tt.argv))

			trackCommandExecution(context.Background(), mapAliasArgs(tt.argv), 0, nil, "")

			require.Len(t, *events, 1)
			assert.Equal(t, "project.console", (*events)[0][tracking.TagCommandName])
			assert.Equal(t, tracking.ResultSuccess, (*events)[0][tracking.TagResult])
		})
	}
}

func TestTrackCommandExecution_ReplacesHyphensAndSpaces(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")

	trackCommandExecution(context.Background(), []string{"extension", "build-me", "./plugin"}, 0, nil, "")

	require.Len(t, *events, 1)
	assert.Equal(t, "extension.build_me", (*events)[0][tracking.TagCommandName])
}

func TestTrackCommandExecution_ExtensionAddGenerator(t *testing.T) {
	originalRoot, originalTrack := rootCmd, trackEvent
	t.Cleanup(func() {
		rootCmd, trackEvent = originalRoot, originalTrack
	})

	rootCmd = &cobra.Command{Use: "shopware-cli"}
	addCmd := &cobra.Command{Use: "add"}
	addCmd.AddCommand(&cobra.Command{
		Use:  "admin-module",
		RunE: func(*cobra.Command, []string) error { return nil },
	})
	extensionCmd := &cobra.Command{Use: "extension"}
	extensionCmd.AddCommand(addCmd)
	rootCmd.AddCommand(extensionCmd)

	var events []map[string]string
	trackEvent = func(_ context.Context, event string, tags map[string]string) {
		assert.Equal(t, tracking.EventCommand, event)
		events = append(events, tags)
	}

	trackCommandExecution(context.Background(), []string{"extension", "add", "admin-module"}, 0, nil, "")

	require.Len(t, events, 1)
	assert.Equal(t, "extension.add.admin_module", events[0][tracking.TagCommandName])
}

type declinedError struct{}

func (declinedError) Error() string { return "declined" }
func (declinedError) Cancelled()    {}

func TestTrackCommandExecution_Result(t *testing.T) {
	tests := []struct {
		name        string
		interrupted bool
		runErr      error
		want        string
	}{
		{name: "success", runErr: nil, want: tracking.ResultSuccess},
		{name: "failure", runErr: errors.New("boom"), want: tracking.ResultFailure},
		{name: "cancelled", runErr: context.Canceled, want: tracking.ResultCancelled},
		{name: "wrapped cancelled", runErr: errors.Join(errors.New("stopped"), context.Canceled), want: tracking.ResultCancelled},
		{name: "interrupted run with a child exit error", interrupted: true, runErr: errors.New("exit status 130"), want: tracking.ResultCancelled},
		{name: "interrupted run that still succeeded", interrupted: true, runErr: nil, want: tracking.ResultSuccess},
		{name: "prompt aborted with ctrl+c", runErr: fmt.Errorf("cannot create project: %w", huh.ErrUserAborted), want: tracking.ResultCancelled},
		{name: "selection dismissed", runErr: tui.ErrFilterSelectCancelled, want: tracking.ResultCancelled},
		{name: "declined prompt", runErr: fmt.Errorf("cannot create project: %w", tracking.NewCancelled("creation cancelled")), want: tracking.ResultCancelled},
		{name: "custom declined error opts in", runErr: fmt.Errorf("cannot continue: %w", declinedError{}), want: tracking.ResultCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := useTrackingTestRoot(t, "shopware-cli")

			ctx := context.Background()
			if tt.interrupted {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			trackCommandExecution(ctx, []string{"project", "console"}, 0, tt.runErr, "")

			require.Len(t, *events, 1)
			assert.Equal(t, tt.want, (*events)[0][tracking.TagResult])
		})
	}
}

func TestTrackCommandExecution_QATimeoutAndParentCancellation(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	parent, cancelParent := context.WithCancel(t.Context())
	defer cancelParent()
	qaCtx, cancelQA := context.WithCancelCause(parent)
	cancelQA(verifier.ErrQATimeout)
	runErr := verifier.QAPhaseError(qaCtx, verifier.QAPhaseToolSetup, fmt.Errorf("cannot load tools: %w", context.Canceled))

	trackCommandExecution(parent, []string{"project", "console"}, 0, runErr, "")
	cancelParent()
	trackCommandExecution(parent, []string{"project", "console"}, 0, runErr, "")

	require.Len(t, *events, 2)
	assert.Equal(t, tracking.ResultFailure, (*events)[0][tracking.TagResult])
	assert.Equal(t, tracking.ResultCancelled, (*events)[1][tracking.TagResult])
}

func TestTrackCommandExecution_Tags(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	ctx := system.WithInteraction(context.Background(), true)

	trackCommandExecution(ctx, []string{"project", "console"}, 2*time.Second, nil, "")

	require.Len(t, *events, 1)
	tags := (*events)[0]
	assert.Equal(t, runtime.GOOS, tags[tracking.TagOS])
	assert.Equal(t, "true", tags[tracking.TagIsTUI])
	assert.Equal(t, strconv.FormatBool(system.IsWSL()), tags[tracking.TagIsWSL])

	durationMS, err := strconv.ParseInt(tags[tracking.TagDurationMS], 10, 64)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, durationMS, int64(2000))
}

// clearCIProviderEnv unsets every variable CIProvider and IsCIEnvironment read.
func clearCIProviderEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"CI", "GITHUB_ACTIONS", "GITLAB_CI", "BITBUCKET_BUILD_NUMBER", "BITBUCKET_REPO_FULL_NAME", "JENKINS_URL", "BUILDKITE", "CIRCLECI", "DRONE", "TEAMCITY_VERSION", "TF_BUILD"} {
		t.Setenv(name, "")
	}
}

func TestTrackCommandExecution_CIProvider(t *testing.T) {
	clearCIProviderEnv(t)
	t.Setenv("GITHUB_ACTIONS", "true")
	events := useTrackingTestRoot(t, "shopware-cli")

	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, nil, "")

	require.Len(t, *events, 1)
	assert.Equal(t, "github", (*events)[0][tracking.TagCIProvider])
}

func TestTrackCommandExecution_NoCIProviderOutsideCI(t *testing.T) {
	clearCIProviderEnv(t)
	events := useTrackingTestRoot(t, "shopware-cli")

	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, nil, "")

	require.Len(t, *events, 1)
	assert.NotContains(t, (*events)[0], tracking.TagCIProvider)
}

func TestTrackCommandExecution_IsTUIFollowsInteraction(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	ctx := system.WithInteraction(context.Background(), false)

	trackCommandExecution(ctx, []string{"project", "console"}, 0, nil, "")

	require.Len(t, *events, 1)
	assert.Equal(t, "false", (*events)[0][tracking.TagIsTUI])
}

func TestTrackCommandExecution_SkipsNonRunnableInvocations(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "no arguments resolves to root", args: nil},
		{name: "root flag only", args: []string{"--help"}},
		{name: "group command without RunE", args: []string{"project"}},
		{name: "unknown command", args: []string{"does-not-exist"}},
		{name: "unknown subcommand", args: []string{"project", "does-not-exist"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := useTrackingTestRoot(t, "shopware-cli")

			trackCommandExecution(context.Background(), tt.args, 0, nil, "")

			assert.Empty(t, *events)
		})
	}
}

func TestTrackCommandExecution_TracksAfterContextCancelled(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var trackCtxErr error
	originalTrack := trackEvent
	trackEvent = func(trackCtx context.Context, event string, tags map[string]string) {
		trackCtxErr = trackCtx.Err()
		originalTrack(trackCtx, event, tags)
	}

	trackCommandExecution(ctx, []string{"project", "console"}, 0, ctx.Err(), "")

	require.Len(t, *events, 1)
	assert.Equal(t, tracking.ResultCancelled, (*events)[0][tracking.TagResult])
	assert.NoError(t, trackCtxErr, "tracking must get a live context even after the command context was cancelled")
}

func TestTrackCommandExecution_MissingDependencies(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	runErr := fmt.Errorf("cannot create project: %w", &system.MissingDependenciesError{Missing: []system.MissingDependency{
		{Name: "Docker", Reason: "not running", ID: "docker_not_running"},
		{Name: "Docker Compose plugin", Reason: "not installed", ID: "compose_plugin_missing"},
	}})

	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, runErr, "")

	require.Len(t, *events, 1)
	tags := (*events)[0]
	assert.Equal(t, tracking.ResultFailure, tags[tracking.TagResult])
	assert.Equal(t, "compose_plugin_missing,docker_not_running", tags[tracking.TagMissing])
	assert.NotContains(t, tags, tracking.TagFailureCategory, "the category list is still open")
}

func TestTrackCommandExecution_PlainFailureHasNoMissingTag(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")

	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, errors.New("boom"), "")

	require.Len(t, *events, 1)
	assert.NotContains(t, (*events)[0], tracking.TagMissing)
}

func TestTrackCommandExecution_ToolReportTags(t *testing.T) {
	tests := []struct {
		name                   string
		cancelled              bool
		report                 *validation.ToolReportError
		failedTools            string
		toolsWithErrorFindings string
	}{
		{
			name:                   "findings only",
			report:                 &validation.ToolReportError{ToolsWithErrorFindings: []string{"builtin", "phpstan"}},
			toolsWithErrorFindings: "builtin,phpstan",
		},
		{
			name:                   "tool failure and findings",
			report:                 &validation.ToolReportError{FailedTools: []string{"eslint"}, ToolsWithErrorFindings: []string{"builtin", "eslint"}},
			failedTools:            "eslint",
			toolsWithErrorFindings: "builtin,eslint",
		},
		{
			name:        "tool failure only",
			report:      &validation.ToolReportError{FailedTools: []string{"phpstan"}},
			failedTools: "phpstan",
		},
		{
			name:      "cancelled run",
			cancelled: true,
			report:    &validation.ToolReportError{FailedTools: []string{"phpstan"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := useTrackingTestRoot(t, "shopware-cli")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancelled {
				cancel()
			}

			trackCommandExecution(ctx, []string{"extension", "build-me"}, 0, fmt.Errorf("cannot validate: %w", tt.report), "")

			require.Len(t, *events, 1)
			tags := (*events)[0]
			for key, want := range map[string]string{tracking.TagFailedTools: tt.failedTools, tracking.TagToolsWithErrorFindings: tt.toolsWithErrorFindings} {
				if want == "" {
					assert.NotContains(t, tags, key)
				} else {
					assert.Equal(t, want, tags[key])
				}
			}
		})
	}
}

func TestTrackCommandExecution_PinnedPHPNotFound(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	runErr := fmt.Errorf("cannot start the development environment: %w", &system.PHPVersionNotFoundError{Pin: "8.3"})

	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, runErr, "")

	require.Len(t, *events, 1)
	assert.Equal(t, tracking.ResultFailure, (*events)[0][tracking.TagResult])
	assert.Equal(t, "php_version", (*events)[0][tracking.TagMissing])
}

func TestTrackCommandExecution_ShopwareVersionTag(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")

	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, nil, "6.7.11.0")
	trackCommandExecution(context.Background(), []string{"project", "console"}, 0, nil, "")

	require.Len(t, *events, 2)
	assert.Equal(t, "6.7.11.0", (*events)[0][tracking.TagShopwareVersion])
	assert.NotContains(t, (*events)[1], tracking.TagShopwareVersion)
}

func TestTrackCommandExecution_FailedStep(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	runErr := errors.Join(tracking.FailedAt("composer_install", errors.New("exit status 2")), errors.New("cannot remove created directory"))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	trackCommandExecution(t.Context(), []string{"project", "create"}, 0, runErr, "")
	trackCommandExecution(cancelled, []string{"project", "create"}, 0, runErr, "")
	trackCommandExecution(t.Context(), []string{"project", "create"}, 0, errors.New("boom"), "")

	require.Len(t, *events, 3)
	assert.Equal(t, "composer_install", (*events)[0][tracking.TagFailedStep])
	assert.Equal(t, tracking.ResultCancelled, (*events)[1][tracking.TagResult])
	assert.Equal(t, "composer_install", (*events)[1][tracking.TagFailedStep], "a cancelled run keeps the step it stopped at")
	assert.NotContains(t, (*events)[2], tracking.TagFailedStep)
}

func TestTrackCommandExecution_CommandTags(t *testing.T) {
	originalTags := commandTags
	t.Cleanup(func() { commandTags = originalTags })
	commandTags = func() map[string]string {
		return map[string]string{tracking.TagExtensionCount: "3", tracking.TagResult: "replaced"}
	}

	tests := []struct {
		name   string
		runErr error
		result string
	}{
		{name: "success", result: tracking.ResultSuccess},
		{name: "failure", runErr: errors.New("boom"), result: tracking.ResultFailure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := useTrackingTestRoot(t, "shopware-cli")

			trackCommandExecution(t.Context(), []string{"project", "console"}, 0, tt.runErr, "")

			require.Len(t, *events, 1)
			assert.Equal(t, "3", (*events)[0][tracking.TagExtensionCount])
			assert.Equal(t, tt.result, (*events)[0][tracking.TagResult])
		})
	}
}

func TestTrackCommandExecution_DeprecatedTag(t *testing.T) {
	events := useTrackingTestRoot(t, "shopware-cli")
	deprecation.Track("flag.extension.validate.reporter")

	trackCommandExecution(t.Context(), []string{"project", "console"}, 0, nil, "")

	require.Len(t, *events, 1)
	assert.Contains(t, (*events)[0][tracking.TagDeprecated], "flag.extension.validate.reporter")
}

func TestProjectShopwareVersion(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PROJECT_ROOT", root)
	for version, want := range map[string]string{
		"v6.7.11.0":       "6.7.11.0",
		"v6.7.0.0-rc1":    "6.7.0.0-rc1",
		"dev-trunk":       "dev-trunk",
		"v6.7.0.0-RC1":    "",
		"6.6.x-dev":       "",
		"6.7.12.x-dev":    "",
		"dev-tmp-0c8ec10": "",
		"dev-feature-xyz": "",
		"6.7.11.0-dev":    "",
	} {
		t.Run(version, func(t *testing.T) {
			lock := fmt.Sprintf(`{"packages":[{"name":"shopware/core","version":%q}],"packages-dev":[]}`, version)
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.lock"), []byte(lock), 0o644))
			assert.Equal(t, want, projectShopwareVersion())
		})
	}
	t.Setenv("PROJECT_ROOT", t.TempDir())
	assert.Empty(t, projectShopwareVersion())
	t.Setenv("PROJECT_ROOT", "")
	t.Chdir(t.TempDir())
	assert.Empty(t, projectShopwareVersion())
}
