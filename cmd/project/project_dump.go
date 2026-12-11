package project

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/go-sql-driver/mysql"
	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/mysqldump"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
)

// passwordFlagPrompt is the sentinel value Cobra sets via NoOptDefVal when
// --password/-p is passed without an argument. Any user with this literal
// string as their password would need to use DATABASE_URL or an env file instead.
const passwordFlagPrompt = "__INTERACTIVE__"

var projectDatabaseDumpCmd = &cobra.Command{
	Use:   "dump",
	Short: "Export the project database as SQL",
	Long: `Export the project database as SQL using the current environment's connection.
Connection flags override individual settings.

For a clean clone, combine --clone-shop with --anonymize to remove transient
data, reset the shop identity and sanitize personal and extension-declared
sensitive data. --clone-shop is shorthand for --clean --reset-identity.

Row limits follow configured ordering, defaulting to newest rows by created_at
when available. They filter dependent tables and retain self-referencing ancestors.
Limits require CREATE and DROP privileges for staging tables.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		projectRoot, cmdExecutor, err := resolveDumpExecutor(cmd)
		if err != nil {
			return err
		}

		mysqlConfig, err := assembleConnectionURI(cmd, cmdExecutor)
		if err != nil {
			return err
		}

		compressionFlag, _ := cmd.Flags().GetString("compression")
		compression, err := mysqldump.ParseCompression(compressionFlag)
		if err != nil {
			return err
		}

		actualProjectConfigPath := shop.SearchConfigPath(cmd.Context(), ".", projectConfigPath)
		projectCfg, err := shop.ReadConfig(cmd.Context(), actualProjectConfigPath, projectConfigPath == "")
		if err != nil {
			return err
		}

		output, _ := cmd.Flags().GetString("output")
		clean, _ := cmd.Flags().GetBool("clean")
		skipCustomerData, _ := cmd.Flags().GetBool("skip-customer-data")
		noData, _ := cmd.Flags().GetStringArray("no-data")
		skipLockTables, _ := cmd.Flags().GetBool("skip-lock-tables")
		anonymize, _ := cmd.Flags().GetBool("anonymize")
		resetIdentity, _ := cmd.Flags().GetBool("reset-identity")
		cloneShop, _ := cmd.Flags().GetBool("clone-shop")
		quick, _ := cmd.Flags().GetBool("quick")
		parallel, _ := cmd.Flags().GetInt("parallel")
		insertIntoLimit, _ := cmd.Flags().GetInt("insert-into-limit")
		insertIntoMaxBytes, _ := cmd.Flags().GetInt("insert-into-max-bytes")
		limits, _ := cmd.Flags().GetStringArray("limit")

		var extensionTables map[string]map[string]string
		var systemConfigRules []shop.SystemConfigRule
		if anonymize {
			if _, err := os.Stat(actualProjectConfigPath); err == nil {
				logging.FromContext(cmd.Context()).Infof("Applying the dump rules of %s from the local checkout", actualProjectConfigPath)
			}

			extensionTables, systemConfigRules, err = anonymizationFromInstalledExtensions(cmd.Context(), cmdExecutor, projectRoot)
			if err != nil {
				return err
			}
		}

		return shop.DumpDatabase(cmd.Context(), mysqlConfig, projectCfg.ConfigDump, shop.DumpDatabaseOptions{
			Output:             output,
			Compression:        compression,
			Clean:              clean || cloneShop,
			SkipCustomerData:   skipCustomerData,
			NoData:             noData,
			Anonymize:          anonymize,
			ResetIdentity:      resetIdentity || cloneShop,
			ExtensionTables:    extensionTables,
			SystemConfigRules:  systemConfigRules,
			SkipLockTables:     skipLockTables,
			Quick:              quick,
			Parallel:           parallel,
			InsertIntoLimit:    insertIntoLimit,
			InsertIntoMaxBytes: insertIntoMaxBytes,
			LimitOverrides:     limits,
		})
	},
}

// assembleConnectionURI resolves the database connection through cmdExecutor
// and applies the connection flags. Without an executor (outside a project and
// without an environment) the process environment and the flags are used.
func assembleConnectionURI(cmd *cobra.Command, cmdExecutor executor.Executor) (*mysql.Config, error) {
	host, _ := cmd.Flags().GetString("host")
	port, _ := cmd.Flags().GetString("port")
	if cmdExecutor == nil {
		cmdExecutor = executor.NewLocal("")
	}

	dbConn, err := cmdExecutor.DatabaseConnection(cmd.Context(), executor.DatabaseEndpoint{Host: host, Port: port})
	if err != nil {
		return nil, err
	}

	username, _ := cmd.Flags().GetString("username")
	password, _ := cmd.Flags().GetString("password")
	db, _ := cmd.Flags().GetString("database")

	if db != "" {
		dbConn.Database = db
	}

	if username != "" {
		dbConn.Username = username
		dbConn.Password = ""
	}

	if cmd.Flags().Changed("password") {
		if password == passwordFlagPrompt {
			if !system.IsInteractionEnabled(cmd.Context()) {
				return nil, errors.New("cannot prompt for password: interaction disabled")
			}

			if !term.IsTerminal(os.Stdin.Fd()) {
				return nil, errors.New("cannot prompt for password: stdin is not a terminal")
			}

			if _, err := fmt.Fprint(cmd.ErrOrStderr(), "Enter MySQL password: "); err != nil {
				return nil, fmt.Errorf("could not write password prompt: %w", err)
			}
			pass, err := term.ReadPassword(os.Stdin.Fd())
			if err != nil {
				return nil, fmt.Errorf("could not read password: %w", err)
			}

			if _, err := fmt.Fprintln(cmd.ErrOrStderr()); err != nil {
				return nil, fmt.Errorf("could not write to stderr: %w", err)
			}

			dbConn.Password = string(pass)
		} else {
			dbConn.Password = password
		}
	}

	if err := applyTLSFlags(cmd, dbConn); err != nil {
		return nil, err
	}

	return dbConn.MySQLConfig()
}

// applyTLSFlags applies --ssl-mode, --ssl-ca, --ssl-cert and --ssl-key on top
// of the TLS settings resolved from the environment. Like the mysql client,
// --ssl-ca without --ssl-mode implies verify-ca and a client certificate
// implies required.
func applyTLSFlags(cmd *cobra.Command, dbConn *executor.DatabaseConnection) error {
	files := []struct {
		flag   string
		target *[]byte
	}{
		{"ssl-ca", &dbConn.TLS.CA},
		{"ssl-cert", &dbConn.TLS.Cert},
		{"ssl-key", &dbConn.TLS.Key},
	}

	for _, f := range files {
		path, _ := cmd.Flags().GetString(f.flag)
		if path == "" {
			continue
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("could not read --%s: %w", f.flag, err)
		}
		*f.target = data
	}

	if cmd.Flags().Changed("ssl-mode") {
		modeFlag, _ := cmd.Flags().GetString("ssl-mode")
		mode, err := executor.ParseTLSMode(modeFlag)
		if err != nil {
			return err
		}
		dbConn.TLS.Mode = mode

		return nil
	}

	caPath, _ := cmd.Flags().GetString("ssl-ca")
	certPath, _ := cmd.Flags().GetString("ssl-cert")

	switch {
	case caPath != "" && (dbConn.TLS.Mode != executor.TLSModeVerifyIdentity):
		dbConn.TLS.Mode = executor.TLSModeVerifyCA
	case certPath != "" && !dbConn.TLS.Enabled():
		dbConn.TLS.Mode = executor.TLSModeRequired
	}

	return nil
}

// anonymizationFromInstalledExtensions collects the anonymize rules of the
// extensions in the dumped environment, not of the local checkout. Without an
// executor (outside a project and without an environment) there are no
// extensions to read, which is logged as a warning.
func anonymizationFromInstalledExtensions(ctx context.Context, cmdExecutor executor.Executor, projectRoot string) (map[string]map[string]string, []shop.SystemConfigRule, error) {
	if cmdExecutor == nil {
		logging.FromContext(ctx).Warn("No Shopware project found, --anonymize applies only the built-in rules and no extension rules")

		return nil, nil, nil
	}

	rules, err := extension.CollectAnonymizationFromEnvironment(ctx, cmdExecutor, projectRoot)
	if err != nil {
		return nil, nil, err
	}

	return rules.Tables, rules.SystemConfig, nil
}

// resolveDumpExecutor resolves the executor like the other database commands,
// but keeps dump usable outside a Shopware project: there it returns no
// executor, so the process environment and the connection flags are all that
// is needed. An explicitly selected environment only needs the project config,
// so outside a project it is read from the current directory (e.g. a folder
// with just .shopware-project.yml targeting an SSH host) instead of being
// ignored.
func resolveDumpExecutor(cmd *cobra.Command) (string, executor.Executor, error) {
	projectRoot, err := shop.FindClosestShopwareProject(environmentName != "")
	if err != nil {
		if environmentName != "" {
			return "", nil, err
		}

		return "", nil, nil
	}

	cmdExecutor, err := resolveExecutor(cmd, projectRoot)
	if err != nil {
		return "", nil, err
	}

	return projectRoot, cmdExecutor, nil
}

func init() {
	projectRootCmd.AddCommand(projectDatabaseDumpCmd)

	// Flag registrations
	projectDatabaseDumpCmd.Flags().String("host", "", "MySQL or MariaDB hostname")
	projectDatabaseDumpCmd.Flags().String("database", "", "MySQL or MariaDB database name")
	projectDatabaseDumpCmd.Flags().StringP("username", "u", "", "MySQL or MariaDB username")
	projectDatabaseDumpCmd.Flags().StringP("password", "p", "", "MySQL or MariaDB password (omit the value to be prompted interactively)")
	projectDatabaseDumpCmd.Flags().Lookup("password").NoOptDefVal = passwordFlagPrompt
	projectDatabaseDumpCmd.Flags().String("port", "", "MySQL or MariaDB port")
	projectDatabaseDumpCmd.Flags().String("ssl-mode", "", "TLS mode of the connection (disabled, preferred, required, verify-ca, verify-identity), defaults to the DATABASE_SSL_* environment variables")
	projectDatabaseDumpCmd.Flags().String("ssl-ca", "", "Path to the CA certificate (PEM) used to verify the server, implies --ssl-mode=verify-ca")
	projectDatabaseDumpCmd.Flags().String("ssl-cert", "", "Path to the client certificate (PEM) for mutual TLS")
	projectDatabaseDumpCmd.Flags().String("ssl-key", "", "Path to the client private key (PEM) for mutual TLS")

	projectDatabaseDumpCmd.Flags().String("output", "dump.sql", "File or - (for stdout)")
	projectDatabaseDumpCmd.Flags().Bool("clean", false, "Exclude data from transient tables (e.g. cart, messenger_messages, message_queue_stats, log_entry)")
	projectDatabaseDumpCmd.Flags().Bool("clone-shop", false, "Shorthand for --clean --reset-identity")
	projectDatabaseDumpCmd.Flags().Bool("skip-customer-data", false, "Exclude customer, order, newsletter, review, document, and related history data while keeping table schemas; includes clean mode")
	projectDatabaseDumpCmd.Flags().StringArray("no-data", nil, "Export only the schema of a table or glob pattern (e.g. 'klarna_*'), can be given multiple times")
	projectDatabaseDumpCmd.Flags().Bool("skip-lock-tables", false, "Skip locking tables during the dump")
	projectDatabaseDumpCmd.Flags().Bool("anonymize", false, "Anonymize personal data, extension-declared columns, and extension system config secrets")
	projectDatabaseDumpCmd.MarkFlagsMutuallyExclusive("skip-customer-data", "anonymize")
	projectDatabaseDumpCmd.Flags().Bool("reset-identity", false, "Remove the shop ID, apps with registration secrets, and their integrations")
	projectDatabaseDumpCmd.Flags().String("compression", "", "Compress the dump (gzip, zstd)")
	projectDatabaseDumpCmd.Flags().Bool("quick", false, "Write one row per INSERT statement")
	projectDatabaseDumpCmd.Flags().Int("parallel", 0, "Number of tables to dump concurrently (0 = disabled)")
	projectDatabaseDumpCmd.Flags().Int("insert-into-limit", 0, "Limit the number of rows per INSERT statement (0 = auto, takes priority over --quick when set)")
	projectDatabaseDumpCmd.Flags().Int("insert-into-max-bytes", mysqldump.DefaultInsertIntoMaxBytes, "Target maximum INSERT size in bytes; a single larger row is written on its own")
	projectDatabaseDumpCmd.Flags().StringArray("limit", nil, "Limit the rows of a table to the newest ones (e.g. order=100), can be given multiple times")

	// Autocomplete registrations
	_ = projectDatabaseDumpCmd.RegisterFlagCompletionFunc("ssl-mode", completeTLSModes)
	_ = projectDatabaseDumpCmd.RegisterFlagCompletionFunc("compression", cobra.FixedCompletions([]string{string(mysqldump.CompressionGzip), string(mysqldump.CompressionZstd)}, cobra.ShellCompDirectiveNoFileComp))
}

// completeTLSModes completes the values of --ssl-mode.
func completeTLSModes(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	modes := make([]string, 0, len(executor.TLSModes))
	for _, mode := range executor.TLSModes {
		modes = append(modes, string(mode))
	}

	return modes, cobra.ShellCompDirectiveNoFileComp
}
