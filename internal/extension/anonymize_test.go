package extension

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
	"github.com/shopware/shopware-cli/logging"
)

func TestReadExtensionConfigAnonymize(t *testing.T) {
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, ".shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    swag_example_token:
      access_token: "''"
      email: faker.Internet.SafeEmail()
  system_config:
    - " SwagExample.config.clientSecret "
    - key: SwagExample.config.merchantEmail
      value: faker.Internet.SafeEmail()
    - key: SwagExample.config.environment
      value: sandbox
    - key: SwagExample.config.enabled
      value: false
    - key: SwagExample.config.optional
      value: null
`)

	cfg, err := readExtensionConfig(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]string{
		"swag_example_token": {
			"access_token": "''",
			"email":        "faker.Internet.SafeEmail()",
		},
	}, cfg.Anonymize.Tables)

	rules := make([]shop.SystemConfigRule, 0, len(cfg.Anonymize.SystemConfig))
	for _, entry := range cfg.Anonymize.SystemConfig {
		rule, err := entry.DumpRule()
		require.NoError(t, err)
		rules = append(rules, rule)
	}
	assert.Equal(t, []shop.SystemConfigRule{
		{
			Key:  "SwagExample.config.clientSecret",
			Omit: true,
		},
		{
			Key:   "SwagExample.config.merchantEmail",
			Faker: "faker.Internet.SafeEmail()",
		},
		{
			Key:      "SwagExample.config.environment",
			HasValue: true,
			Value:    "sandbox",
		},
		{
			Key:      "SwagExample.config.enabled",
			HasValue: true,
			Value:    false,
		},
		{
			Key:      "SwagExample.config.optional",
			HasValue: true,
			Value:    nil,
		},
	}, rules)
}

func TestValidateAnonymize(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		message string
	}{
		{
			name: "invalid table",
			yaml: `
anonymize:
  tables:
    bad-name:
      token: "NULL"
`,
			message: `invalid table name "bad-name"`,
		},
		{
			name: "invalid column",
			yaml: `
anonymize:
  tables:
    swag_example_token:
      bad-column: "NULL"
`,
			message: `invalid column name "bad-column"`,
		},
		{
			name: "missing expression",
			yaml: `
anonymize:
  tables:
    swag_example_token:
      access_token: ""
`,
			message: "rewrite expression is required",
		},
		{
			name: "empty columns",
			yaml: `
anonymize:
  tables:
    swag_example_token: {}
`,
			message: "at least one column is required",
		},
		{
			name: "invalid system config key",
			yaml: `
anonymize:
  system_config:
    - "has space"
`,
			message: "invalid system_config key",
		},
		{
			name: "omit and value",
			yaml: `
anonymize:
  system_config:
    - key: SwagExample.config.secret
      omit: true
      value: sandbox
`,
			message: "sets omit and value",
		},
		{
			name: "omit false without value",
			yaml: `
anonymize:
  system_config:
    - key: SwagExample.config.secret
      omit: false
`,
			message: "omit: false without a value",
		},
		{
			name: "duplicate key",
			yaml: `
anonymize:
  system_config:
    - SwagExample.config.secret
    - key: SwagExample.config.secret
      value: sandbox
`,
			message: "duplicate configuration key",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			testhelper.WriteFile(t, filepath.Join(dir, ".shopware-extension.yml"), "compatibility_date: \"2026-01-01\"\n"+tc.yaml)

			_, err := readExtensionConfig(t.Context(), dir)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.message)
		})
	}
}

func TestCollectAnonymizationMergesExtensions(t *testing.T) {
	project := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(project, "bin", "console"), "")
	testhelper.WriteFile(t, filepath.Join(project, "composer.json"), testhelper.ComposerJSON{
		Require: map[string]string{"shopware/core": "~6.6.0"},
	}.String())

	writePlugin(t, project, "AaaPlugin", "Swag\\Aaa\\AaaPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    swag_shared:
      secret: "'from-aaa'"
    aaa_token:
      access_token: "''"
  system_config:
    - Aaa.config.secret
`)
	writePlugin(t, project, "ZzzPlugin", "Swag\\Zzz\\ZzzPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    swag_shared:
      secret: "'from-zzz'"
      extra: "NULL"
    zzz_customer:
      email: faker.Internet.SafeEmail()
  system_config:
    - Zzz.config.token
    - key: Aaa.config.secret
      value: sandbox
`)
	writePlugin(t, project, "QuietPlugin", "Swag\\Quiet\\QuietPlugin", `
compatibility_date: "2026-01-01"
`)
	vendorDir := filepath.Join(project, "vendor", "swag", "vendor-plugin")
	testhelper.WriteFile(t, filepath.Join(vendorDir, "composer.json"), testhelper.PluginComposer("swag/vendor-plugin", "1.2.0", `Swag\Vendor\VendorPlugin`).String())
	testhelper.WriteFile(t, filepath.Join(vendorDir, ".shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    swag_vendor_token:
      token: "NULL"
  system_config:
    - VendorPlugin.config.apiKey
`)
	testhelper.WriteFile(t, filepath.Join(project, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "swag/vendor-plugin",
			Version: "1.2.0",
			Type:    "shopware-platform-plugin",
		},
	))

	core, logs := observer.New(zap.InfoLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())

	rules, err := CollectAnonymization(ctx, project)
	require.NoError(t, err)

	assert.Equal(t, map[string]map[string]string{
		"swag_shared": {
			"secret": "'from-aaa'",
			"extra":  "NULL",
		},
		"aaa_token": {
			"access_token": "''",
		},
		"zzz_customer": {
			"email": "faker.Internet.SafeEmail()",
		},
		"swag_vendor_token": {
			"token": "NULL",
		},
	}, rules.Tables)
	assert.Equal(t, []shop.SystemConfigRule{
		{
			Key:  "Aaa.config.secret",
			Omit: true,
		},
		{
			Key:  "VendorPlugin.config.apiKey",
			Omit: true,
		},
		{
			Key:  "Zzz.config.token",
			Omit: true,
		},
	}, rules.SystemConfig)

	var warnings []string
	for _, entry := range logs.All() {
		if entry.Level == zap.WarnLevel {
			warnings = append(warnings, entry.Message)
		}
	}
	conflict := strings.Join(warnings, "\n")
	assert.Contains(t, conflict, "ZzzPlugin")
	assert.Contains(t, conflict, "AaaPlugin")
	assert.Contains(t, conflict, "swag_shared.secret")
	assert.Contains(t, conflict, "Aaa.config.secret")

	var merged string
	for _, entry := range logs.All() {
		if strings.Contains(entry.Message, "Merging anonymization rules from extensions") {
			merged = entry.Message
		}
	}
	assert.Contains(t, merged, "4 tables")
	assert.Contains(t, merged, "3 system config keys")
}

func TestCollectAnonymizationFailsOnUnreadableConfig(t *testing.T) {
	project := t.TempDir()
	writePlugin(t, project, "AaaPlugin", "Swag\\Aaa\\AaaPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    aaa_token:
      access_token: "''"
`)
	writePlugin(t, project, "BrokenPlugin", "Swag\\Broken\\BrokenPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  system_config:
    - key: Broken.config.secret
      omitt: true
`)

	_, err := CollectAnonymization(t.Context(), project)

	var configErr *ConfigError
	require.ErrorAs(t, err, &configErr)
	assert.True(t, strings.HasSuffix(configErr.Path, filepath.Join("BrokenPlugin", ".config", "shopware-extension.yml")))
}

func TestCollectAnonymizationCombinesJSONRemove(t *testing.T) {
	project := t.TempDir()
	writePlugin(t, project, "AaaPlugin", "Swag\\Aaa\\AaaPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    customer:
      custom_fields: "JSON_REMOVE(custom_fields, '$.aaa_vat', '$.aaa_phone')"
`)
	writePlugin(t, project, "ZzzPlugin", "Swag\\Zzz\\ZzzPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    customer:
      custom_fields: "json_remove(custom_fields, '$.zzz_token')"
`)
	writePlugin(t, project, "RepeatPlugin", "Swag\\Repeat\\RepeatPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    customer:
      custom_fields: "JSON_REMOVE(custom_fields, '$.aaa_vat', '$.aaa_phone')"
`)
	require.NoError(t, os.MkdirAll(filepath.Join(project, "custom", "plugins", "not-an-extension"), 0o755))

	rules, err := CollectAnonymization(t.Context(), project)
	require.NoError(t, err)

	assert.Equal(t, "JSON_REMOVE(custom_fields, '$.aaa_vat', '$.aaa_phone', '$.zzz_token')", rules.Tables["customer"]["custom_fields"])
}

func TestCollectAnonymizationJSONRemoveConflicts(t *testing.T) {
	cases := []struct {
		name        string
		expressions []string
		want        string
		warnings    int
	}{
		{
			name:        "preserve a single expression",
			expressions: []string{" json_remove( `CUSTOM_FIELDS` , '$.secret' ) "},
			want:        " json_remove( `CUSTOM_FIELDS` , '$.secret' ) ",
		},
		{
			name: "merge quoted columns and paths containing commas",
			expressions: []string{
				"json_remove(`CUSTOM_FIELDS`, '$.\"first,secret\"')",
				"JSON_REMOVE(custom_fields, '$.second', '$.third')",
			},
			want: "JSON_REMOVE(`CUSTOM_FIELDS`, '$.\"first,secret\"', '$.second', '$.third')",
		},
		{
			name: "skip repeated inputs after merging array paths",
			expressions: []string{
				"JSON_REMOVE(custom_fields, '$.secrets[0]')",
				"JSON_REMOVE(custom_fields, '$.tokens[0]')",
				"JSON_REMOVE(custom_fields, '$.secrets[0]')",
				"JSON_REMOVE(custom_fields, '$.tokens[0]')",
			},
			want: "JSON_REMOVE(custom_fields, '$.secrets[0]', '$.tokens[0]')",
		},
		{
			name: "skip an already merged expression",
			expressions: []string{
				"JSON_REMOVE(custom_fields, '$.secrets[0]')",
				"JSON_REMOVE(custom_fields, '$.tokens[0]')",
				"JSON_REMOVE(custom_fields, '$.secrets[0]', '$.tokens[0]')",
			},
			want: "JSON_REMOVE(custom_fields, '$.secrets[0]', '$.tokens[0]')",
		},
		{
			name:        "keep an earlier non JSON rewrite",
			expressions: []string{"NULL", "JSON_REMOVE(custom_fields, '$.secret')"},
			want:        "NULL",
			warnings:    1,
		},
		{
			name:        "reject a later non JSON rewrite",
			expressions: []string{"JSON_REMOVE(custom_fields, '$.secret')", "NULL"},
			want:        "JSON_REMOVE(custom_fields, '$.secret')",
			warnings:    1,
		},
		{
			name:        "reject a different source column",
			expressions: []string{"JSON_REMOVE(custom_fields, '$.secret')", "JSON_REMOVE(other_fields, '$.token')"},
			want:        "JSON_REMOVE(custom_fields, '$.secret')",
			warnings:    1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			for i, expression := range tc.expressions {
				name := fmt.Sprintf("Plugin%d", i)
				writePlugin(t, project, name, "Swag\\"+name+"\\"+name, fmt.Sprintf(`
compatibility_date: "2026-01-01"
anonymize:
  tables:
    Customer:
      Custom_Fields: %q
`, expression))
			}
			core, logs := observer.New(zap.WarnLevel)
			ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())

			rules, err := CollectAnonymization(ctx, project)

			require.NoError(t, err)
			assert.Equal(t, tc.want, rules.Tables["customer"]["custom_fields"])
			assert.Equal(t, tc.warnings, logs.FilterLevelExact(zap.WarnLevel).Len())
		})
	}
}

func TestCollectAnonymizationFailsOnInvalidComposerLock(t *testing.T) {
	for _, unreadable := range []bool{false, true} {
		t.Run(fmt.Sprintf("unreadable=%t", unreadable), func(t *testing.T) {
			project := t.TempDir()
			writePlugin(t, project, "ValidPlugin", "Swag\\Valid\\ValidPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  system_config:
    - Valid.config.secret
`)
			lockPath := filepath.Join(project, "composer.lock")
			if unreadable {
				require.NoError(t, os.Mkdir(lockPath, 0o755))
			} else {
				testhelper.WriteFile(t, lockPath, "{ invalid json")
			}

			rules, err := CollectAnonymization(t.Context(), project)

			require.Error(t, err)
			assert.Empty(t, rules)
			extensions, discoveryErr := FindExtensionsFromProject(t.Context(), project, false)
			require.Error(t, discoveryErr)
			assert.Len(t, extensions, 1)
		})
	}
}

func TestCollectAnonymizationFailsOnBrokenComposerPackage(t *testing.T) {
	project := t.TempDir()
	vendorDir := filepath.Join(project, "vendor", "swag", "broken-plugin")
	testhelper.WriteFile(t, filepath.Join(vendorDir, "composer.json"), "{ not json")
	testhelper.WriteFile(t, filepath.Join(vendorDir, ".shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  system_config:
    - BrokenPlugin.config.apiKey
`)
	testhelper.WriteFile(t, filepath.Join(project, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "swag/broken-plugin",
			Version: "1.0.0",
			Type:    "shopware-platform-plugin",
		},
	))

	_, err := CollectAnonymization(t.Context(), project)

	var packageErr *ComposerPackageError
	require.ErrorAs(t, err, &packageErr)
	assert.Equal(t, "swag/broken-plugin", packageErr.Package)
}

func TestCollectAnonymizationSkipsUninstalledComposerPackage(t *testing.T) {
	project := t.TempDir()
	writePlugin(t, project, "AaaPlugin", "Swag\\Aaa\\AaaPlugin", `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    aaa_token:
      access_token: "''"
`)
	testhelper.WriteFile(t, filepath.Join(project, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "swag/not-installed",
			Version: "1.0.0",
			Type:    "shopware-platform-plugin",
		},
	))

	rules, err := CollectAnonymization(t.Context(), project)
	require.NoError(t, err)

	assert.Equal(t, map[string]map[string]string{"aaa_token": {"access_token": "''"}}, rules.Tables)
}

func TestReadExtensionConfigRejectsUnknownAnonymizeField(t *testing.T) {
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, ".shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  system-config:
    - SwagExample.config.clientSecret
`)

	_, err := readExtensionConfig(t.Context(), dir)
	var configErr *ConfigError
	assert.ErrorAs(t, err, &configErr)

	testhelper.WriteFile(t, filepath.Join(dir, ".shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
`)
	_, err = readExtensionConfig(t.Context(), dir)
	assert.NoError(t, err)
}

func TestReadExtensionConfigAnonymizeYAMLMerge(t *testing.T) {
	for _, field := range []string{"system_config", "system-config"} {
		t.Run(field, func(t *testing.T) {
			dir := t.TempDir()
			// Unrelated fields remain accepted; only anonymize rejects unknown keys.
			testhelper.WriteFile(t, filepath.Join(dir, ".shopware-extension.yml"), fmt.Sprintf(`
compatibility_date: "2026-01-01"
defaults: &defaults
  %s:
    - SwagExample.config.clientSecret
anonymize:
  <<: *defaults
  tables:
    customer:
      custom_fields: "JSON_REMOVE(custom_fields, '$.secret')"
`, field))

			cfg, err := readExtensionConfig(t.Context(), dir)

			if field == "system-config" {
				var configErr *ConfigError
				require.ErrorAs(t, err, &configErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, cfg.Anonymize.SystemConfig, 1)
			assert.Equal(t, "SwagExample.config.clientSecret", cfg.Anonymize.SystemConfig[0].Key)
			assert.Equal(t, "JSON_REMOVE(custom_fields, '$.secret')", cfg.Anonymize.Tables["customer"]["custom_fields"])
		})
	}
}

func writePlugin(t *testing.T, project, folder, class, config string) {
	t.Helper()
	dir := filepath.Join(project, "custom", "plugins", folder)
	testhelper.WriteFile(t, filepath.Join(dir, "composer.json"), testhelper.PluginComposer("swag/"+folder, "1.0.0", class).String())
	testhelper.WriteFile(t, filepath.Join(dir, ".config", "shopware-extension.yml"), config)
}
