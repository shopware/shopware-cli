package environment

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shopware/shopware-cli/internal/shop"
)

// Setting names one editable value of an environment.
type Setting string

const (
	SettingName         Setting = "name"
	SettingURL          Setting = "url"
	SettingHost         Setting = "host"
	SettingDirectory    Setting = "directory"
	SettingUser         Setting = "user"
	SettingPort         Setting = "port"
	SettingIdentityFile Setting = "identity_file"
	SettingPHPBinary    Setting = "php_binary"
)

// Overviews lists the environments of a project config with their remembered
// status, most recently tested first.
func Overviews(cfg *shop.Config, store *Store, now time.Time) []Overview {
	overviews := make([]Overview, 0, len(cfg.Environments))
	for _, name := range slices.Sorted(maps.Keys(cfg.Environments)) {
		if env := cfg.Environments[name]; env != nil {
			overviews = append(overviews, store.Describe(name, env, now))
		}
	}
	slices.SortStableFunc(overviews, func(a, b Overview) int {
		return cmp.Or(b.TestedAt.Compare(a.TestedAt), strings.Compare(a.Name, b.Name))
	})
	return overviews
}
