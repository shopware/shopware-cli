package upgrade

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/shyim/go-composer"
	"github.com/shyim/go-version"

	"github.com/shopware/shopware-cli/internal/deploymenthelper"
	"github.com/shopware/shopware-cli/internal/extension"
)

// shopwarePlatformPackages are the packages pinned to the chosen Shopware
// version during the upgrade. Only packages already required by the project
// are touched.
var shopwarePlatformPackages = []string{
	"shopware/core",
	"shopware/administration",
	"shopware/storefront",
	"shopware/elasticsearch",
}

// lockedExtension describes a Composer-managed Shopware extension from
// composer.lock.
type lockedExtension struct {
	name          string
	version       string
	pathInstalled bool
}

// applyTargetConstraints pins the required Shopware platform packages to the
// target version, updates Composer-managed extensions to their resolved
// versions (leaving unchanged extensions untouched when resolved is non-nil,
// or relaxing only the upper bound to ">=installed" when resolved is nil so
// Composer can upgrade without downgrading), and makes sure the Deployment
// Helper is required. It returns a human-readable list of the changes it made.
func applyTargetConstraints(c *composer.Json, target string, extensions []lockedExtension, resolved map[string]string) []string {
	var changes []string

	for _, pkg := range shopwarePlatformPackages {
		if c.Require == nil {
			break
		}
		current, ok := c.Require[pkg]
		if !ok || current == target {
			continue
		}
		changes = append(changes, fmt.Sprintf("%s: %s -> %s", pkg, current, target))
		c.Require[pkg] = target
	}

	var resolvedLower map[string]string
	if resolved != nil {
		resolvedLower = make(map[string]string, len(resolved))
		for k, v := range resolved {
			resolvedLower[strings.ToLower(k)] = v
		}
	}

	requireKeys := make(map[string]string, len(c.Require))
	for k := range c.Require {
		requireKeys[strings.ToLower(k)] = k
	}

	for _, ext := range extensions {
		if c.Require == nil {
			break
		}
		reqKey, ok := requireKeys[strings.ToLower(ext.name)]
		if !ok {
			continue
		}
		current := c.Require[reqKey]
		// Path-repository packages stay at their local files; opening the
		// constraint cannot discover a newer published release.
		if ext.pathInstalled {
			continue
		}

		var constraint string
		if resolved != nil {
			// When a resolution result is available, only update extensions
			// whose version actually changed; leave unchanged constraints
			// untouched when they already admit the locked version, otherwise
			// pin the approved locked version so the real composer update
			// cannot conflict with or downgrade an out-of-sync root constraint.
			to := resolvedLower[strings.ToLower(ext.name)]
			if to == "" {
				if ext.version == "" || constraintSatisfies(current, ext.version) {
					continue
				}
				constraint = ext.version
			} else {
				constraint = to
			}
		} else {
			constraint = minVersionConstraint(ext.version)
			if constraint == "" {
				continue
			}
		}

		if current == constraint {
			continue
		}
		changes = append(changes, fmt.Sprintf("%s: %s -> %s", reqKey, current, constraint))
		c.Require[reqKey] = constraint
	}

	if deploymenthelper.EnsureRequired(c) {
		changes = append(changes, deploymentHelperPackage+": added")
	}

	return changes
}

// constraintSatisfies reports whether rawConstraint admits installed. It
// returns true for unparseable/dev constraints or versions so non-semver
// requirements are left untouched.
func constraintSatisfies(rawConstraint, installed string) bool {
	c, err := version.NewConstraint(strings.TrimSpace(rawConstraint))
	if err != nil {
		return true
	}
	v, err := version.NewVersion(strings.TrimPrefix(strings.TrimSpace(installed), "v"))
	if err != nil {
		return true
	}
	return c.Check(v)
}

// minVersionConstraint builds a lower-bounded constraint (">=<version>") from
// an installed lock version so Composer may keep or upgrade the extension
// without silently downgrading it. Returns "" for dev/non-semver versions (the
// caller keeps the existing constraint untouched) and "*" only when no
// installed version is known.
func minVersionConstraint(installed string) string {
	v := strings.TrimPrefix(strings.TrimSpace(installed), "v")
	if v == "" {
		return "*"
	}
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "dev-") || strings.HasSuffix(lower, "-dev") {
		return ""
	}
	if _, err := version.NewVersion(v); err != nil {
		return ""
	}
	return ">=" + v
}

// lockedExtensions lists the Composer-managed Shopware extensions
// (plugins, apps, bundles) recorded in composer.lock along with their
// installed version and whether they come from a path repository.
func lockedExtensions(projectRoot string) ([]lockedExtension, error) {
	lock, err := composer.ReadLock(filepath.Join(projectRoot, "composer.lock"))
	if err != nil {
		return nil, fmt.Errorf("read composer.lock: %w", err)
	}

	var packages []lockedExtension
	for _, pkg := range lock.Packages {
		switch pkg.Type {
		case extension.ComposerTypePlugin, extension.ComposerTypeApp, extension.ComposerTypeBundle:
			packages = append(packages, lockedExtension{
				name:          pkg.Name,
				version:       strings.TrimPrefix(pkg.Version, "v"),
				pathInstalled: pkg.Dist.Type == "path",
			})
		}
	}
	return packages, nil
}

// PreviewComposerChanges returns the exact composer.json constraint changes
// RewriteComposerJSON would make, without modifying any file.
func (u *ProjectUpgrader) PreviewComposerChanges(target string, resolved map[string]string) []string {
	c, err := composer.ReadJson(filepath.Join(u.projectRoot, "composer.json"))
	if err != nil {
		return nil
	}

	extensions, err := lockedExtensions(u.projectRoot)
	if err != nil {
		return nil
	}

	return applyTargetConstraints(c, target, extensions, resolved)
}

// RewriteComposerJSON applies the target constraints to the project's real
// composer.json and saves it, pinning changed extensions to the versions the
// preflight resolution picked. Used by the runner after the user confirmed
// the plan.
func (u *ProjectUpgrader) RewriteComposerJSON(target string, resolved map[string]string) ([]string, error) {
	c, err := composer.ReadJson(filepath.Join(u.projectRoot, "composer.json"))
	if err != nil {
		return nil, err
	}

	extensions, err := lockedExtensions(u.projectRoot)
	if err != nil {
		return nil, err
	}

	changes := applyTargetConstraints(c, target, extensions, resolved)
	if err := c.Save(); err != nil {
		return nil, err
	}
	return changes, nil
}

// SuggestComposerName derives a valid Composer package name from the OS
// username and the project directory name, e.g. "shyim/acme-shop" for
// "/srv/shops/Acme Shop". It falls back to the "shopware" vendor when no
// usable username is available. It is the pre-filled value of the wizard's
// package-name prompt.
func SuggestComposerName(projectRoot string) string {
	name := sanitizeComposerPart(filepath.Base(projectRoot))
	if name == "" {
		name = "production"
	}
	return defaultComposerVendor() + "/" + name
}

// defaultComposerVendor returns the OS username sanitized into a valid Composer
// vendor, falling back to "shopware" when it cannot be determined or contains
// no usable characters.
func defaultComposerVendor() string {
	if u, err := user.Current(); err == nil && u != nil {
		if v := sanitizeComposerPart(u.Username); v != "" {
			return v
		}
	}
	for _, env := range []string{"USER", "LOGNAME", "USERNAME"} {
		if v := sanitizeComposerPart(os.Getenv(env)); v != "" {
			return v
		}
	}
	return "shopware"
}

// sanitizeComposerPart lowers s and collapses every run of characters outside
// Composer's allowed set into a single dash, trimming leading/trailing dashes
// so the result fits the package-name pattern. It returns "" when nothing
// usable remains.
func sanitizeComposerPart(s string) string {
	s = strings.ToLower(s)

	var b strings.Builder
	separator := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			separator = false
			continue
		}
		// Collapse every run of invalid characters into a single dash; a
		// leading dash would violate the package-name pattern.
		if !separator && b.Len() > 0 {
			b.WriteByte('-')
			separator = true
		}
	}

	return strings.Trim(b.String(), "-")
}

// SetComposerName validates name against Composer's package-name rule and
// writes it into the project's composer.json. The upgrade refuses to run
// without one (see the composer-name readiness check), so the wizard offers
// to set it in place.
func (u *ProjectUpgrader) SetComposerName(name string) error {
	if err := ValidateComposerName(name); err != nil {
		return err
	}

	c, err := composer.ReadJson(filepath.Join(u.projectRoot, "composer.json"))
	if err != nil {
		return fmt.Errorf("read composer.json: %w", err)
	}

	c.Name = name
	if err := c.Save(); err != nil {
		return fmt.Errorf("write composer.json: %w", err)
	}
	return nil
}

// renderUpgradeManifest returns the project's composer.json with the target
// constraints applied, without touching any project file. Used for the
// resolution check — extensions get ">=installed" so the solver can discover
// matching newer releases without silently downgrading installed extensions.
func (u *ProjectUpgrader) renderUpgradeManifest(target string) ([]byte, error) {
	c, err := composer.ReadJson(filepath.Join(u.projectRoot, "composer.json"))
	if err != nil {
		return nil, err
	}

	extensions, err := lockedExtensions(u.projectRoot)
	if err != nil {
		return nil, err
	}
	applyTargetConstraints(c, target, extensions, nil)

	out, err := json.MarshalIndent(c, "", "    ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
