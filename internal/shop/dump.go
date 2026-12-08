package shop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/shopware/shopware-cli/internal/mysqldump"
)

// DumpDatabaseOptions configures DumpDatabase. CLI concerns such as resolving
// the database credentials and prompting for passwords intentionally live
// outside this type.
type DumpDatabaseOptions struct {
	// Output is the destination file path, or "-" for stdout
	Output string
	// Compression compresses the dump output, parsed via mysqldump.ParseCompression
	Compression mysqldump.Compression
	// Clean excludes volatile tables (cart, messenger_messages, ...) from the data dump
	Clean bool
	// SkipCustomerData excludes customer and order data, includes Clean
	SkipCustomerData bool
	// NoData adds table names or glob patterns to export with schema only.
	NoData []string
	// Anonymize rewrites customer related columns with faker data and merges
	// extension-declared tables and system config keys
	Anonymize bool
	// ResetIdentity removes the source app identity and registrations, preserving
	// disconnected records according to foreign key rules.
	ResetIdentity bool
	// ExtensionTables are column rewrites declared by installed extensions.
	// Applied only when Anonymize is true. Project dump.rewrite values and the built-in rules win.
	ExtensionTables map[string]map[string]string
	// SystemConfigRules anonymize system_config rows declared by installed extensions.
	// Applied only when Anonymize is true. A project rewrite of configuration_value wins
	// over replacement values. Omitted keys are still excluded.
	SystemConfigRules []SystemConfigRule
	// SkipLockTables disables locking the tables during the dump
	SkipLockTables bool
	// Quick enables the mysqldump quick mode
	Quick bool
	// Parallel controls how many tables are dumped concurrently (0 = disabled)
	Parallel int
	// InsertIntoLimit caps the rows per INSERT statement (0 = auto, takes priority over Quick when set)
	InsertIntoLimit int
	// InsertIntoMaxBytes targets the maximum INSERT size in bytes (0 = default).
	// Individual rows larger than the target are emitted on their own.
	InsertIntoMaxBytes int
	// LimitOverrides contains "table=rows" entries limiting the dumped rows per table
	LimitOverrides []string
	// SkipPublicFileRows excludes the media rows of files in the public
	// filesystem, for exports without these files.
	SkipPublicFileRows bool
	// SkipPrivateFileRows excludes the media and import/export file rows of
	// files in the private filesystem, for exports without these files.
	SkipPrivateFileRows bool
}

// DumpDatabase dumps the database described by sqlCfg to opts.Output and
// returns the written path, which carries the compression suffix. cfg may be
// nil; dump options are applied to cfg in place.
func DumpDatabase(ctx context.Context, sqlCfg *mysql.Config, cfg *ConfigDump, opts DumpDatabaseOptions) (string, error) {
	connector, err := mysql.NewConnector(sqlCfg)
	if err != nil {
		return "", err
	}

	db := sql.OpenDB(connector)
	defer func() { _ = db.Close() }()

	return dumpDatabase(ctx, db, cfg, opts)
}

func dumpDatabase(ctx context.Context, db *sql.DB, cfg *ConfigDump, opts DumpDatabaseOptions) (string, error) {
	cfg, err := prepareDumpConfig(cfg, opts)
	if err != nil {
		return "", err
	}

	dumper := mysqldump.NewMySQLDumper(db)
	configureDumper(dumper, cfg, opts)

	w, output, err := mysqldump.OpenOutput(opts.Output, opts.Compression)
	if err != nil {
		return "", err
	}
	defer func() { _ = w.Close() }()

	if err := dumper.Dump(ctx, w); err != nil {
		return "", explainDumpError(err, opts.SkipCustomerData || cfg.SkipCustomerData)
	}

	// Closing flushes the compressor into the file; report flush errors
	// instead of silently producing a truncated dump.
	if err := w.Close(); err != nil {
		return "", err
	}

	return output, nil
}

// explainDumpError adds actionable guidance while preserving the database error.
func explainDumpError(err error, skipCustomerData bool) error {
	var databaseError *mysql.MySQLError
	if errors.As(err, &databaseError) && databaseError.Number == 1227 {
		privileges := strings.ToUpper(databaseError.Message)
		if strings.Contains(privileges, "RELOAD") || strings.Contains(privileges, "FLUSH_TABLES") {
			return fmt.Errorf("cannot lock tables for dump: %w; use \"--skip-lock-tables\" to dump without table locks", err)
		}
	}

	var references *mysqldump.ExcludedReferenceError
	if !skipCustomerData || !errors.As(err, &references) {
		return err
	}

	tables := make([]string, 0, len(references.Conflicts))
	for _, conflict := range references.Conflicts {
		tables = append(tables, conflict.ChildTable)
	}
	slices.Sort(tables)
	tables = slices.Compact(tables)

	var snippet strings.Builder
	snippet.WriteString("dump:\n  skip_customer_data_tables:\n")
	for _, table := range tables {
		snippet.WriteString("    - " + strconv.Quote(table) + "\n")
	}
	return fmt.Errorf(
		"%w\nreview these tables and add those whose data should be excluded to "+
			"\"dump.skip_customer_data_tables\" in \".config/shopware-project.yml\":\n%s",
		err,
		snippet.String(),
	)
}

// configureDumper applies the prepared dump config and options.
func configureDumper(dumper *mysqldump.Dumper, cfg *ConfigDump, opts DumpDatabaseOptions) {
	dumper.LockTables = !opts.SkipLockTables
	dumper.Quick = opts.Quick
	dumper.Parallel = opts.Parallel
	dumper.InsertIntoLimit = opts.InsertIntoLimit
	dumper.InsertIntoMaxBytes = opts.InsertIntoMaxBytes
	dumper.SelectMap = cfg.Rewrite
	dumper.WhereMap = cfg.Where
	dumper.NoData = cfg.NoData
	dumper.Ignore = cfg.Ignore
	dumper.LimitMap = cfg.Limit
	if exclusions := fileRowExclusions(opts.SkipPublicFileRows, opts.SkipPrivateFileRows); len(exclusions) > 0 {
		dumper.ExcludeMap = exclusions
		// Rows that require a file left out of the export are left out too.
		// This applies to every exclusion, so combined with ResetIdentity,
		// rows restricting the deletion of excluded apps are dropped as well
		// instead of failing the dump.
		dumper.ExcludeRestrictedReferences = true
	}
	if opts.ResetIdentity {
		dumper.BuildRowExclusions = resetIdentityExclusions
	}
}

// prepareDumpConfig applies data exclusions, identity reset, anonymization, and limits to cfg.
// Extension tables are merged after the built-in customer anonymization, so they
// only fill columns that neither the project nor the built-in rules set. Extension
// system config keys own system_config.configuration_value unless the project already rewrote it.
func prepareDumpConfig(cfg *ConfigDump, opts DumpDatabaseOptions) (*ConfigDump, error) {
	if cfg == nil {
		cfg = &ConfigDump{}
	}

	if opts.Anonymize && (opts.SkipCustomerData || cfg.SkipCustomerData) {
		return nil, errors.New("cannot anonymize a dump with customer data excluded: disable \"--skip-customer-data\" and \"dump.skip_customer_data\"")
	}

	cfg.NoData = appendMissing(cfg.NoData, opts.NoData)
	if opts.SkipCustomerData || cfg.SkipCustomerData {
		cfg.EnableSkipCustomerData()
	}

	if opts.Clean {
		cfg.EnableClean()
	}

	if opts.ResetIdentity {
		cfg.EnableResetIdentity()
	}

	if opts.Anonymize {
		projectOwnsSystemConfigValue := cfg.hasColumnRewrite("system_config", "configuration_value")
		cfg.EnableAnonymization()
		cfg.MergeRewrite(opts.ExtensionTables)
		rewrite, where, err := BuildSystemConfigAnonymization(opts.SystemConfigRules)
		if err != nil {
			return nil, err
		}
		if !projectOwnsSystemConfigValue && rewrite != "" {
			cfg.forceRewrite("system_config", "configuration_value", rewrite)
		}
		cfg.mergeWhere("system_config", where)
	}

	if err := applyLimitOverrides(cfg, opts.LimitOverrides); err != nil {
		return nil, err
	}

	cfg.NormalizeFakerExpressions()

	return cfg, nil
}

// applyLimitOverrides merges "table=rows" entries into the dump config,
// keeping a configured OrderBy of the table.
func applyLimitOverrides(cfg *ConfigDump, overrides []string) error {
	for _, override := range overrides {
		table, rows, ok := strings.Cut(override, "=")
		if !ok {
			return fmt.Errorf("invalid --limit %q, expected format table=rows (e.g. order=100)", override)
		}

		rowCount, err := strconv.Atoi(rows)
		if err != nil || rowCount < 1 {
			return fmt.Errorf("invalid --limit %q, rows must be a positive number", override)
		}

		if cfg.Limit == nil {
			cfg.Limit = make(map[string]mysqldump.TableLimit)
		}

		limit := cfg.Limit[table]
		limit.Rows = rowCount
		cfg.Limit[table] = limit
	}

	return nil
}
