package mysqldump

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
)

func getDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	assert.Nil(t, err)
	return db, mock
}

func getInternalMySQLInstance(db *sql.DB) *Dumper {
	return NewMySQLDumper(db)
}

func mockPrefetchSchemas(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLES.*TABLE_TYPE = 'BASE TABLE'").
		WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME", "ENGINE", "TABLE_COLLATION", "TABLE_COMMENT", "ROW_FORMAT", "AUTO_INCREMENT"}))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.COLUMNS.*WHERE TABLE_SCHEMA = DATABASE()").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "COLUMN_NAME", "COLUMN_TYPE", "CHARACTER_SET_NAME", "IS_NULLABLE", "COLUMN_DEFAULT",
			"EXTRA", "COLLATION_NAME", "COLUMN_COMMENT", "GENERATION_EXPRESSION",
		}))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.COLUMNS.*TABLE_SCHEMA = 'information_schema'.*TABLE_NAME = 'STATISTICS'.*COLUMN_NAME = 'EXPRESSION'").
		WillReturnRows(sqlmock.NewRows([]string{"COUNT(*)"}).
			AddRow(1))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.STATISTICS.*WHERE TABLE_SCHEMA = DATABASE()").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "INDEX_NAME", "COLUMN_NAME", "NON_UNIQUE", "INDEX_TYPE", "SUB_PART", "COLLATION", "INDEX_COMMENT", "SEQ_IN_INDEX",
		}))

	mock.ExpectQuery("SELECT COUNT.*KEY_COLUMN_USAGE.*").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))
	mock.ExpectQuery("SELECT COUNT.*REFERENTIAL_CONSTRAINTS.*").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))

	mock.ExpectQuery("SELECT DISTINCT.*FROM INFORMATION_SCHEMA.KEY_COLUMN_USAGE.*").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "CONSTRAINT_NAME", "COLUMN_NAME", "REFERENCED_TABLE_NAME",
			"REFERENCED_COLUMN_NAME", "UPDATE_RULE", "DELETE_RULE", "ORDINAL_POSITION",
		}))

	mock.ExpectQuery("SELECT COUNT.*FROM INFORMATION_SCHEMA.COLUMNS.*TABLE_NAME = 'CHECK_CONSTRAINTS'.*COLUMN_NAME = 'TABLE_NAME'").
		WillReturnRows(sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(0))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLE_CONSTRAINTS.*CHECK_CONSTRAINTS.*").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "CONSTRAINT_NAME", "CHECK_CLAUSE",
		}))
}

func TestMySQLFlushTable(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectExec("FLUSH TABLES `table`").WillReturnResult(sqlmock.NewResult(0, 1))
	_, err := dumper.mysqlFlushTable(t.Context(), "table")
	assert.Nil(t, err)
}

func TestDumpTableDataDirectSkipsLockingForLimitFilteredTables(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.LockTables = true
	dumper.limitWhere = map[string]string{"table": "`id` IN (SELECT 1)"}

	// No FLUSH TABLES expectation: the limit condition contains a subquery,
	// so locking must be skipped and the count query is the first statement.
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM `table` WHERE `id` IN \\(SELECT 1\\)").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))

	var buf bytes.Buffer
	assert.NoError(t, dumper.dumpTableDataDirect(t.Context(), &buf, "table"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMySQLUnlockTables(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectExec("UNLOCK TABLES").WillReturnResult(sqlmock.NewResult(0, 1))
	_, err := dumper.mysqlUnlockTables(t.Context())
	assert.Nil(t, err)
}

func TestMySQLGetTables(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("table1", "BASE TABLE").
			AddRow("table2", "BASE TABLE"),
	)
	tables, err := dumper.getTables(t.Context())
	assert.Equal(t, []string{"table1", "table2"}, tables)
	assert.Nil(t, err)
}

func TestMySQLGetTablesHandlingErrorWhenListingTables(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	expectedErr := errors.New("broken")
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnError(expectedErr)
	tables, err := dumper.getTables(t.Context())
	assert.Equal(t, []string{}, tables)
	assert.Equal(t, expectedErr, err)
}

func TestMySQLGetTablesHandlingErrorWhenScanningRow(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).AddRow(1, nil),
	)
	tables, err := dumper.getTables(t.Context())
	assert.Equal(t, []string{}, tables)
	assert.NotNil(t, err)
}

func TestMySQLDumpCreateTable(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)

	// Mock batch prefetch queries
	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLES.*TABLE_TYPE = 'BASE TABLE'").
		WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME", "ENGINE", "TABLE_COLLATION", "TABLE_COMMENT", "ROW_FORMAT", "AUTO_INCREMENT"}).
			AddRow("table", "InnoDB", "utf8mb4_unicode_ci", "", "Dynamic", nil))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.COLUMNS.*WHERE TABLE_SCHEMA = DATABASE()").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "COLUMN_NAME", "COLUMN_TYPE", "CHARACTER_SET_NAME", "IS_NULLABLE", "COLUMN_DEFAULT",
			"EXTRA", "COLLATION_NAME", "COLUMN_COMMENT", "GENERATION_EXPRESSION",
		}).
			AddRow("table", "id", "bigint(20)", nil, "NO", nil, "AUTO_INCREMENT", nil, "", nil).
			AddRow("table", "name", "varchar(255)", "utf8mb4", "NO", nil, "", "utf8mb4_unicode_ci", "", nil))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.COLUMNS.*TABLE_SCHEMA = 'information_schema'.*TABLE_NAME = 'STATISTICS'.*COLUMN_NAME = 'EXPRESSION'").
		WillReturnRows(sqlmock.NewRows([]string{"COUNT(*)"}).
			AddRow(1))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.STATISTICS.*WHERE TABLE_SCHEMA = DATABASE()").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "INDEX_NAME", "COLUMN_NAME", "EXPRESSION", "NON_UNIQUE", "INDEX_TYPE", "SUB_PART", "COLLATION", "INDEX_COMMENT", "SEQ_IN_INDEX",
		}).
			AddRow("table", "PRIMARY", "id", nil, 0, "BTREE", nil, "A", "", 1).
			AddRow("table", "idx_name", "name", nil, 1, "BTREE", nil, "A", "", 1))

	mock.ExpectQuery("SELECT COUNT.*KEY_COLUMN_USAGE.*").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))
	mock.ExpectQuery("SELECT COUNT.*REFERENTIAL_CONSTRAINTS.*").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))

	mock.ExpectQuery("SELECT DISTINCT.*FROM INFORMATION_SCHEMA.KEY_COLUMN_USAGE.*").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "CONSTRAINT_NAME", "COLUMN_NAME", "REFERENCED_TABLE_NAME",
			"REFERENCED_COLUMN_NAME", "UPDATE_RULE", "DELETE_RULE", "ORDINAL_POSITION",
		}))

	mock.ExpectQuery("SELECT COUNT.*FROM INFORMATION_SCHEMA.COLUMNS.*TABLE_NAME = 'CHECK_CONSTRAINTS'.*COLUMN_NAME = 'TABLE_NAME'").
		WillReturnRows(sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(0))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLE_CONSTRAINTS.*CHECK_CONSTRAINTS.*").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "CONSTRAINT_NAME", "CHECK_CLAUSE",
		}))

	// Prefetch schemas first
	err := dumper.prefetchAllSchemas(t.Context(), []string{"table"})
	assert.Nil(t, err)

	str, err := dumper.getCreateTableStatement("table")

	assert.Nil(t, err)
	assert.Contains(t, str, "DROP TABLE IF EXISTS `table`")
	assert.Contains(t, str, "CREATE TABLE `table`")
	assert.Contains(t, str, "`id` bigint(20) NOT NULL AUTO_INCREMENT")
	assert.Contains(t, str, "`name` varchar(255) NOT NULL")
	assert.Contains(t, str, "PRIMARY KEY (`id`)")
	assert.Contains(t, str, "KEY `idx_name` (`name`)")
	assert.Contains(t, str, "ENGINE=InnoDB")
}

func TestMySQLDumpCreateTableHandlingErrorWhenScanningRows(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)

	// Return an error from the first batch query (table metadata)
	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLES.*TABLE_TYPE = 'BASE TABLE'").
		WillReturnError(errors.New("table not found"))

	err := dumper.prefetchAllSchemas(t.Context(), []string{"table"})
	assert.NotNil(t, err)
}

func TestRewriteSelectExpression(t *testing.T) {
	assert.Equal(t, "'{{- faker.Internet.SafeEmail() -}}'", rewriteSelectExpression("{{- faker.Internet.SafeEmail() -}}"))
	assert.Equal(t, "'faker.Person.FirstName()'", rewriteSelectExpression("faker.Person.FirstName()"))
	assert.Equal(t, "NOW()", rewriteSelectExpression("NOW()"))

	expression := "CASE WHEN `configuration_key` = 'A.config.email' THEN '{\"_value\":\"{{- faker.Internet.SafeEmail() -}}\"}' ELSE `configuration_value` END"
	assert.Equal(t, expression, rewriteSelectExpression(expression))

	assert.Equal(t, "'qa+{{- faker.Internet.User() -}}@example.com'", rewriteSelectExpression("qa+{{- faker.Internet.User() -}}@example.com"))
	assert.Equal(t, "IF(company IS NULL, company, '{{- faker.Person.Name() -}}')", rewriteSelectExpression("IF(company IS NULL, company, '{{- faker.Person.Name() -}}')"))
	assert.Equal(t, "CONCAT('it''s ', '{{- faker.Person.Name() -}}')", rewriteSelectExpression("CONCAT('it''s ', '{{- faker.Person.Name() -}}')"))
}

func TestMySQLGetColumnsForSelect(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.SelectMap = map[string]map[string]string{"table": {"col2": "NOW()"}}
	mock.ExpectQuery("SELECT \\* FROM `table` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"col1", "col2", "col3"}).AddRow("a", "b", "c"),
	)
	columns, err := dumper.getColumnsForSelect(t.Context(), "table", true)
	assert.Nil(t, err)
	assert.Equal(t, []string{"`col1`", "NOW() AS `col2`", "`col3`"}, columns)

	// Test that exclusion columns (e.g., generated columns) are always excluded from data dump
	dumper.mapExclusionColumns = map[string][]string{"table": {"col1"}}
	mock.ExpectQuery("SELECT \\* FROM `table` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"col1", "col2", "col3"}).AddRow("a", "b", "c"),
	)
	columns, err = dumper.getColumnsForSelect(t.Context(), "table", true)
	assert.Nil(t, err)
	assert.Equal(t, []string{"NOW() AS `col2`", "`col3`"}, columns)
}

func TestMySQLGetColumnsForSelectHandlingErrorWhenQuerying(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.SelectMap = map[string]map[string]string{"table": {"col2": "NOW()"}}
	err := errors.New("broken")
	mock.ExpectQuery("SELECT \\* FROM `table` LIMIT 1").WillReturnError(err)
	columns, dErr := dumper.getColumnsForSelect(t.Context(), "table", true)
	assert.Equal(t, dErr, err)
	assert.Empty(t, columns)
}

func TestMySQLGetSelectQueryFor(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.SelectMap = map[string]map[string]string{"table": {"c2": "NOW()"}}
	dumper.WhereMap = map[string]string{"table": "c1 > 0"}
	mock.ExpectQuery("SELECT \\* FROM `table` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"c1", "c2"}).AddRow("a", "b"),
	)
	_, query, err := dumper.getSelectQueryFor(t.Context(), "table")
	assert.Nil(t, err)
	assert.Equal(t, "SELECT `c1`, NOW() AS `c2` FROM `table` WHERE c1 > 0", query)
}

func TestMySQLGetSelectQueryForHandlingError(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.SelectMap = map[string]map[string]string{"table": {"c2": "NOW()"}}
	dumper.WhereMap = map[string]string{"table": "c1 > 0"}
	dErr := errors.New("broken")
	mock.ExpectQuery("SELECT \\* FROM `table` LIMIT 1").WillReturnError(dErr)
	_, query, err := dumper.getSelectQueryFor(t.Context(), "table")
	assert.Equal(t, dErr, err)
	assert.Equal(t, "", query)
}

func TestMySQLGetRowCount(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.WhereMap = map[string]string{"table": "c1 > 0"}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM `table` WHERE c1 > 0").WillReturnRows(
		sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(1234),
	)
	count, err := dumper.rowCount(t.Context(), "table")
	assert.Nil(t, err)
	assert.Equal(t, uint64(1234), count)
}

func TestMySQLGetRowCountHandlingError(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.WhereMap = map[string]string{"table": "c1 > 0"}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM `table` WHERE c1 > 0").WillReturnRows(
		sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(nil),
	)
	count, err := dumper.rowCount(t.Context(), "table")
	assert.NotNil(t, err)
	assert.Equal(t, uint64(0), count)
}

func TestMySQLDumpTableHeader(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM `table`").WillReturnRows(
		sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(1234),
	)
	str, count, err := dumper.getTableHeader(t.Context(), "table")
	assert.Equal(t, uint64(1234), count)
	assert.Nil(t, err)
	assert.Contains(t, str, "Data for table `table`")
	assert.Contains(t, str, "1234 rows")
}

func TestMySQLDumpTableHeaderHandlingError(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM `table`").WillReturnRows(
		sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(nil),
	)
	_, count, err := dumper.getTableHeader(t.Context(), "table")
	assert.Equal(t, uint64(0), count)
	assert.NotNil(t, err)
}

func TestMySQLDumpTableLockWrite(t *testing.T) {
	dumper := getInternalMySQLInstance(nil)
	str := dumper.getLockTableWriteStatement("table")
	assert.Contains(t, str, "LOCK TABLES `table` WRITE;")
}

func TestMySQLDumpUnlockTables(t *testing.T) {
	dumper := getInternalMySQLInstance(nil)
	str := dumper.getUnlockTablesStatement()
	assert.Contains(t, str, "UNLOCK TABLES;")
}

func TestMySQLDumpTableData(t *testing.T) {
	db, mock := getDB(t)
	buffer := bytes.NewBuffer(make([]byte, 0))

	dumper := getInternalMySQLInstance(db)
	dumper.Quick = true // Use quick mode to get one row per insert

	r := []struct {
		ID    int
		Value string
	}{
		{1, "Lettuce"},
		{2, "Cabbage"},
		{3, "Cucumber"},
		{4, "Potatoes"},
		{5, "Carrot"},
		{6, "Leek"},
	}

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	rows := sqlmock.NewRows([]string{"id", "vegetable_list"})
	for _, row := range r {
		rows.AddRow(row.ID, row.Value)
	}
	mock.ExpectQuery("SELECT `id`, `vegetable` FROM `vegetable_list`").
		WillReturnRows(rows)

	assert.Nil(t, dumper.dumpTableData(t.Context(), buffer, "vegetable_list"))

	assert.Equal(t, strings.Count(buffer.String(), "INSERT INTO `vegetable_list` (`id`, `vegetable`) VALUES"), 6)

	for _, row := range r {
		assert.Contains(t, buffer.String(), fmt.Sprintf("'%s'", row.Value))
	}
}

func TestMySQLDumpTableData_InsertIntoLimit(t *testing.T) {
	db, mock := getDB(t)
	buffer := bytes.NewBuffer(make([]byte, 0))

	dumper := getInternalMySQLInstance(db)
	dumper.InsertIntoLimit = 2

	r := []struct {
		ID    int
		Value string
	}{
		{1, "Lettuce"},
		{2, "Cabbage"},
		{3, "Cucumber"},
		{4, "Potatoes"},
		{5, "Carrot"},
		{6, "Leek"},
	}

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	rows := sqlmock.NewRows([]string{"id", "vegetable"})
	for _, row := range r {
		rows.AddRow(row.ID, row.Value)
	}
	mock.ExpectQuery("SELECT `id`, `vegetable` FROM `vegetable_list`").
		WillReturnRows(rows)

	assert.Nil(t, dumper.dumpTableData(t.Context(), buffer, "vegetable_list"))

	assert.Equal(t, strings.Count(buffer.String(), "INSERT INTO `vegetable_list` (`id`, `vegetable`) VALUES"), 3)

	for _, row := range r {
		assert.Contains(t, buffer.String(), fmt.Sprintf("'%s'", row.Value))
	}
}

func TestMySQLDumpTableData_InsertIntoLimitZeroFallback(t *testing.T) {
	db, mock := getDB(t)
	buffer := bytes.NewBuffer(make([]byte, 0))

	dumper := getInternalMySQLInstance(db)
	dumper.InsertIntoLimit = 0 // Should fall back to default (100)

	r := []struct {
		ID    int
		Value string
	}{
		{1, "Lettuce"},
		{2, "Cabbage"},
		{3, "Cucumber"},
	}

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	rows := sqlmock.NewRows([]string{"id", "vegetable"})
	for _, row := range r {
		rows.AddRow(row.ID, row.Value)
	}
	mock.ExpectQuery("SELECT `id`, `vegetable` FROM `vegetable_list`").
		WillReturnRows(rows)

	assert.Nil(t, dumper.dumpTableData(t.Context(), buffer, "vegetable_list"))

	// With default limit of 100, all 3 rows should be in a single INSERT
	assert.Equal(t, 1, strings.Count(buffer.String(), "INSERT INTO `vegetable_list` (`id`, `vegetable`) VALUES"))

	for _, row := range r {
		assert.Contains(t, buffer.String(), fmt.Sprintf("'%s'", row.Value))
	}
}

func TestMySQLDumpTableData_QuickModeWithInsertIntoLimit(t *testing.T) {
	db, mock := getDB(t)
	buffer := bytes.NewBuffer(make([]byte, 0))

	dumper := getInternalMySQLInstance(db)
	dumper.Quick = true
	dumper.InsertIntoLimit = 3 // InsertIntoLimit should take priority over Quick

	r := []struct {
		ID    int
		Value string
	}{
		{1, "Lettuce"},
		{2, "Cabbage"},
		{3, "Cucumber"},
		{4, "Potatoes"},
		{5, "Carrot"},
		{6, "Leek"},
	}

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	rows := sqlmock.NewRows([]string{"id", "vegetable"})
	for _, row := range r {
		rows.AddRow(row.ID, row.Value)
	}
	mock.ExpectQuery("SELECT `id`, `vegetable` FROM `vegetable_list`").
		WillReturnRows(rows)

	assert.Nil(t, dumper.dumpTableData(t.Context(), buffer, "vegetable_list"))

	// InsertIntoLimit=3 should take priority over Quick mode, so 6 rows / 3 = 2 INSERT statements
	assert.Equal(t, 2, strings.Count(buffer.String(), "INSERT INTO `vegetable_list` (`id`, `vegetable`) VALUES"))

	for _, row := range r {
		assert.Contains(t, buffer.String(), fmt.Sprintf("'%s'", row.Value))
	}
}

func TestMySQLDumpTableData_QuickModeWithoutInsertIntoLimit(t *testing.T) {
	db, mock := getDB(t)
	buffer := bytes.NewBuffer(make([]byte, 0))

	dumper := getInternalMySQLInstance(db)
	dumper.Quick = true
	dumper.InsertIntoLimit = 0 // Not set, Quick mode should apply (1 row per INSERT)

	r := []struct {
		ID    int
		Value string
	}{
		{1, "Lettuce"},
		{2, "Cabbage"},
		{3, "Cucumber"},
	}

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	mock.ExpectQuery("SELECT \\* FROM `vegetable_list` LIMIT 1").WillReturnRows(
		sqlmock.NewRows([]string{"id", "vegetable"}).
			AddRow(1, "Lettuce"),
	)

	rows := sqlmock.NewRows([]string{"id", "vegetable"})
	for _, row := range r {
		rows.AddRow(row.ID, row.Value)
	}
	mock.ExpectQuery("SELECT `id`, `vegetable` FROM `vegetable_list`").
		WillReturnRows(rows)

	assert.Nil(t, dumper.dumpTableData(t.Context(), buffer, "vegetable_list"))

	// Quick mode with no InsertIntoLimit should produce 1 INSERT per row
	assert.Equal(t, 3, strings.Count(buffer.String(), "INSERT INTO `vegetable_list` (`id`, `vegetable`) VALUES"))

	for _, row := range r {
		assert.Contains(t, buffer.String(), fmt.Sprintf("'%s'", row.Value))
	}
}

func TestMySQLDumpTableDataHandlingErrorFromSelectAllDataFor(t *testing.T) {
	db, mock := getDB(t)
	buffer := bytes.NewBuffer(make([]byte, 0))
	dumper := getInternalMySQLInstance(db)
	err := errors.New("fail")
	mock.ExpectQuery("SELECT \\* FROM `table` LIMIT 1").WillReturnError(err)
	assert.Equal(t, err, dumper.dumpTableData(t.Context(), buffer, "table"))
}

func Test_mySQL_parseBinaryRelations(t *testing.T) {
	db, _ := getDB(t)
	type args struct {
		table       string
		createTable string
		expectedMap map[string][]string
	}
	tests := []struct {
		name string
		args args
	}{
		{
			"manage create table successfully",
			args{
				"table",
				`CREATE TABLE ` + "`table`" + ` (
  ` + "`id`" + ` binary(16) NOT NULL AUTO_INCREMENT,
  ` + "`s`" + ` char(60) DEFAULT NULL,
  PRIMARY KEY (` + "`id`" + `)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
				map[string][]string{
					"table": {"id"},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(
			tt.name, func(t *testing.T) {
				d := getInternalMySQLInstance(db)
				d.parseBinaryRelations(tt.args.table, tt.args.createTable)
				assert.Equal(t, d.mapBins, tt.args.expectedMap)
			},
		)
	}
}

func Test_mySQL_removeGeneratedColumns(t *testing.T) {
	db, _ := getDB(t)
	type args struct {
		table         string
		createTable   string
		strippedTable string
		expectedMap   map[string][]string
	}
	tests := []struct {
		name string
		args args
	}{
		{
			"removes successfully generated columns",
			args{
				"table",
				`CREATE TABLE ` + "`table`" + ` (
  ` + "`id`" + ` binary(16) NOT NULL AUTO_INCREMENT,
  ` + "`s`" + ` char(60) DEFAULT NULL,
  ` + "`reversed`" + ` varchar(500) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci GENERATED ALWAYS AS (reverse(` +
					"`keyword`" + `)) STORED
  PRIMARY KEY (` + "`id`" + `)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
				`CREATE TABLE ` + "`table`" + ` (
  ` + "`id`" + ` binary(16) NOT NULL AUTO_INCREMENT,
  ` + "`s`" + ` char(60) DEFAULT NULL,
  PRIMARY KEY (` + "`id`" + `)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
				map[string][]string{
					"table": {"reversed"},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(
			tt.name, func(t *testing.T) {
				d := getInternalMySQLInstance(db)
				d.excludeGeneratedColumns(tt.args.table, tt.args.createTable)
				assert.Equal(t, d.mapExclusionColumns, tt.args.expectedMap)
			},
		)
	}
}

func Test_mySQL_isColumnBinary(t *testing.T) {
	db, _ := getDB(t)
	type args struct {
		table      string
		columnName string
		m          map[string][]string
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			"should get true",
			args{
				"table",
				"id",
				map[string][]string{
					"table": {"id"},
				},
			},
			true,
		},
		{
			"should get false",
			args{
				"table",
				"potatoes",
				map[string][]string{
					"table": {"id"},
				},
			},
			false,
		},
		{
			"should get false",
			args{
				"cabbage",
				"id",
				map[string][]string{
					"table": {"id"},
				},
			},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(
			tt.name, func(t *testing.T) {
				d := getInternalMySQLInstance(db)
				d.mapBins = tt.args.m
				assert.Equalf(
					t,
					tt.want,
					d.isColumnBinary(tt.args.table, tt.args.columnName),
					"isColumnBinary(%v, %v)",
					tt.args.table,
					tt.args.columnName,
				)
			},
		)
	}
}

func Test_mySQL_isColumnExcluded(t *testing.T) {
	db, _ := getDB(t)
	type args struct {
		table      string
		columnName string
		m          map[string][]string
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			"should get true",
			args{
				"table",
				"id",
				map[string][]string{
					"table": {"id"},
				},
			},
			true,
		},
		{
			"should get false",
			args{
				"table",
				"potatoes",
				map[string][]string{
					"table": {"id"},
				},
			},
			false,
		},
		{
			"should get false",
			args{
				"cabbage",
				"id",
				map[string][]string{
					"table": {"id"},
				},
			},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(
			tt.name, func(t *testing.T) {
				d := getInternalMySQLInstance(db)
				d.mapExclusionColumns = tt.args.m
				assert.Equalf(
					t,
					tt.want,
					d.isColumnExcluded(tt.args.table, tt.args.columnName),
					"isColumnBinary(%v, %v)",
					tt.args.table,
					tt.args.columnName,
				)
			},
		)
	}
}

func Test_mySQL_ignoresTable(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("OLD_table", "BASE TABLE"),
	)

	// Mock batch prefetch queries (table is ignored, so no schemas to prefetch)
	mockPrefetchSchemas(mock)

	// Expect SHOW FULL TABLES query for views
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Expect SHOW TRIGGERS query since triggers are dumped by default
	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}),
	)

	dumper := getInternalMySQLInstance(db)

	dumper.Ignore = []string{"OLD_table"}

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)

	if err != nil {
		t.Error(err)
	}

	expected := "SET NAMES utf8mb4;\nSET FOREIGN_KEY_CHECKS = 0;\n\nSET FOREIGN_KEY_CHECKS = 1;\n"
	if b.String() != expected {
		t.Errorf("No tables should be dumped, expected:\n%s\ngot:\n%s", expected, b.String())
	}
}

func Test_expandTablePattern(t *testing.T) {
	tables := []string{"cart", "customer", "customer_address", "OLD_table", "order_customer"}

	tests := []struct {
		name    string
		pattern string
		want    []string
		wantErr bool
	}{
		{"exact name", "cart", []string{"cart"}, false},
		{"exact name not in table list", "not_existing", []string{"not_existing"}, false},
		{"exact name is case-insensitive", "old_TABLE", []string{"old_table"}, false},
		{"prefix wildcard", "customer*", []string{"customer", "customer_address"}, false},
		{"suffix wildcard", "*customer", []string{"customer", "order_customer"}, false},
		{"wildcard is case-insensitive", "OLD_*", []string{"old_table"}, false},
		{"wildcard without matches", "product*", []string{}, false},
		{"single character wildcard", "car?", []string{"cart"}, false},
		{"invalid pattern", "customer[", nil, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandTablePattern(tt.pattern, tables)
			if tt.wantErr {
				assert.NotNil(t, err)
				return
			}
			assert.Nil(t, err)
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

func Test_buildFilterMap(t *testing.T) {
	tables := []string{"cart", "customer", "customer_address", "order_customer"}

	filterMap, err := buildFilterMap(tables, []string{"customer*"}, []string{"cart", "customer_address"})
	assert.Nil(t, err)
	assert.Equal(t, map[string]string{
		"cart":             IgnoreMapPlacement,
		"customer":         NoDataMapPlacement,
		"customer_address": IgnoreMapPlacement,
	}, filterMap)
}

func Test_mySQL_ignoresTableWildcard(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("OLD_table", "BASE TABLE").
			AddRow("OLD_archive", "BASE TABLE"),
	)

	// Mock batch prefetch queries (all tables are ignored, so no schemas to prefetch)
	mockPrefetchSchemas(mock)

	// Expect SHOW FULL TABLES query for views
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Expect SHOW TRIGGERS query since triggers are dumped by default
	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}),
	)

	dumper := getInternalMySQLInstance(db)

	dumper.Ignore = []string{"old_*"}

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)

	if err != nil {
		t.Error(err)
	}

	expected := "SET NAMES utf8mb4;\nSET FOREIGN_KEY_CHECKS = 0;\n\nSET FOREIGN_KEY_CHECKS = 1;\n"
	if b.String() != expected {
		t.Errorf("No tables should be dumped, expected:\n%s\ngot:\n%s", expected, b.String())
	}
}

func Test_mySQL_noDataTableWildcard(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("customer", "BASE TABLE").
			AddRow("customer_address", "BASE TABLE"),
	)

	// Mock batch prefetch queries with both tables
	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLES.*TABLE_TYPE = 'BASE TABLE'").
		WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME", "ENGINE", "TABLE_COLLATION", "TABLE_COMMENT", "ROW_FORMAT", "AUTO_INCREMENT"}).
			AddRow("customer", "InnoDB", "utf8mb4_unicode_ci", "", "Dynamic", nil).
			AddRow("customer_address", "InnoDB", "utf8mb4_unicode_ci", "", "Dynamic", nil))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.COLUMNS.*WHERE TABLE_SCHEMA = DATABASE()").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "COLUMN_NAME", "COLUMN_TYPE", "CHARACTER_SET_NAME", "IS_NULLABLE", "COLUMN_DEFAULT",
			"EXTRA", "COLLATION_NAME", "COLUMN_COMMENT", "GENERATION_EXPRESSION",
		}).
			AddRow("customer", "id", "bigint(20)", nil, "NO", nil, "AUTO_INCREMENT", nil, "", nil).
			AddRow("customer_address", "id", "bigint(20)", nil, "NO", nil, "AUTO_INCREMENT", nil, "", nil))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.COLUMNS.*TABLE_SCHEMA = 'information_schema'.*TABLE_NAME = 'STATISTICS'.*COLUMN_NAME = 'EXPRESSION'").
		WillReturnRows(sqlmock.NewRows([]string{"COUNT(*)"}).
			AddRow(1))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.STATISTICS.*WHERE TABLE_SCHEMA = DATABASE()").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "INDEX_NAME", "COLUMN_NAME", "NON_UNIQUE", "INDEX_TYPE", "SUB_PART", "COLLATION", "INDEX_COMMENT", "SEQ_IN_INDEX",
		}))

	mock.ExpectQuery("SELECT COUNT.*KEY_COLUMN_USAGE.*").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))
	mock.ExpectQuery("SELECT COUNT.*REFERENTIAL_CONSTRAINTS.*").
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))

	mock.ExpectQuery("SELECT DISTINCT.*FROM INFORMATION_SCHEMA.KEY_COLUMN_USAGE.*").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "CONSTRAINT_NAME", "COLUMN_NAME", "REFERENCED_TABLE_NAME",
			"REFERENCED_COLUMN_NAME", "UPDATE_RULE", "DELETE_RULE", "ORDINAL_POSITION",
		}))

	mock.ExpectQuery("SELECT COUNT.*FROM INFORMATION_SCHEMA.COLUMNS.*TABLE_NAME = 'CHECK_CONSTRAINTS'.*COLUMN_NAME = 'TABLE_NAME'").
		WillReturnRows(sqlmock.NewRows([]string{"COUNT(*)"}).AddRow(0))

	mock.ExpectQuery("SELECT.*FROM INFORMATION_SCHEMA.TABLE_CONSTRAINTS.*CHECK_CONSTRAINTS.*").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_NAME", "CONSTRAINT_NAME", "CHECK_CLAUSE",
		}))

	// Expect SHOW FULL TABLES query for views
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Expect SHOW TRIGGERS query since triggers are dumped by default
	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}),
	)

	dumper := getInternalMySQLInstance(db)

	dumper.NoData = []string{"customer*"}

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)
	assert.Nil(t, err)

	assert.Contains(t, b.String(), "CREATE TABLE `customer`")
	assert.Contains(t, b.String(), "CREATE TABLE `customer_address`")
	assert.NotContains(t, b.String(), "INSERT INTO")
	assert.NotContains(t, b.String(), "Data for table")
}

func Test_mySQL_invalidTablePattern(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("customer", "BASE TABLE"),
	)

	dumper := getInternalMySQLInstance(db)

	dumper.NoData = []string{"customer["}

	err := dumper.Dump(t.Context(), new(strings.Builder))
	assert.NotNil(t, err)
	assert.Contains(t, err.Error(), "invalid table pattern")
}

func Test_mySQL_dumpsTriggers(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Mock batch prefetch queries (no tables)
	mockPrefetchSchemas(mock)

	// Expect SHOW FULL TABLES query for views
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}).AddRow(
			"ins_sum", "INSERT", "OLD_table", "BEGIN\n\tINSERT INTO `OLD_table` (`id`, `name`) VALUES (1, 'test');\nEND", "BEFORE", "2019-01-01 00:00:00", "NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION", "root@localhost", "utf8", "utf8_general_ci", "utf8_general_ci",
		),
	)

	mock.ExpectQuery("SHOW CREATE TRIGGER `ins_sum`").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "sql_mode", "Statement", "character_set_client", "Definer", "collation_connection", "Database Collation"}).AddRow(
			"ins_sum", "ONLY_FULL_GROUP_BY", "CREATE DEFINER=`root`@`%` TRIGGER `ins_sum` BEFORE INSERT ON `account` FOR EACH ROW SET @sum = @sum + NEW.amount", "", "", "", "",
		),
	)

	dumper := getInternalMySQLInstance(db)

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)

	if err != nil {
		t.Error(err)
	}

	if !strings.Contains(b.String(), "DROP TRIGGER IF EXISTS `ins_sum`;") {
		t.Error("Trigger not dropped")
	}

	// DEFINER is always stripped now
	if !strings.Contains(b.String(), "CREATE TRIGGER `ins_sum` BEFORE INSERT ON `account` FOR EACH ROW SET @sum = @sum + NEW.amount;") {
		t.Error("Trigger not dumped")
	}

	// Delimiter is always //
	if !strings.Contains(b.String(), "DELIMITER //") {
		t.Error("Trigger escaping is missing")
	}

	if !strings.Contains(b.String(), "DELIMITER ;") {
		t.Error("Trigger escaping reset is missing")
	}
}

func Test_mySQL_dumpsTriggersIgnoresDefiners(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Mock batch prefetch queries (no tables)
	mockPrefetchSchemas(mock)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}).AddRow(
			"OLD_table", "INSERT", "OLD_table", "BEGIN\n\tINSERT INTO `OLD_table` (`id`, `name`) VALUES (1, 'test');\nEND", "BEFORE", "2019-01-01 00:00:00", "NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION", "root@localhost", "utf8", "utf8_general_ci", "utf8_general_ci",
		),
	)

	mock.ExpectQuery("SHOW CREATE TRIGGER `OLD_table`").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "sql_mode", "Statement", "character_set_client", "Definer", "collation_connection", "Database Collation"}).AddRow(
			"OLD_table", "ONLY_FULL_GROUP_BY", "CREATE DEFINER=`root`@`%` TRIGGER `ins_sum` BEFORE INSERT ON `account` FOR EACH ROW SET @sum = @sum + NEW.amount", "", "", "", "",
		),
	)

	dumper := getInternalMySQLInstance(db)

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)

	if err != nil {
		t.Error(err)
	}

	if !strings.Contains(b.String(), "CREATE TRIGGER `ins_sum` BEFORE INSERT ON `account` FOR EACH ROW SET @sum = @sum + NEW.amount;") {
		t.Error("Trigger not dumped")
	}
}

func TestMySQLGetViews(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("view1", "VIEW").
			AddRow("table1", "BASE TABLE").
			AddRow("view2", "VIEW"),
	)
	views, err := dumper.getViews(t.Context())
	assert.Equal(t, []string{"view1", "view2"}, views)
	assert.Nil(t, err)
}

func TestMySQLGetViewsHandlingErrorWhenListingViews(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	expectedErr := errors.New("broken")
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnError(expectedErr)
	views, err := dumper.getViews(t.Context())
	assert.Equal(t, []string{}, views)
	assert.Equal(t, expectedErr, err)
}

func TestMySQLGetViewsHandlingErrorWhenScanningRow(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).AddRow(1, nil),
	)
	views, err := dumper.getViews(t.Context())
	assert.Equal(t, []string{}, views)
	assert.NotNil(t, err)
}

func TestMySQLDumpView(t *testing.T) {
	var ddl = "CREATE ALGORITHM=UNDEFINED DEFINER=`root`@`localhost` SQL SECURITY DEFINER VIEW `user_view` AS SELECT `id`, `name` FROM `users`"
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SHOW CREATE VIEW `user_view`").WillReturnRows(
		sqlmock.NewRows([]string{"View", "Create View", "character_set_client", "collation_connection"}).
			AddRow("user_view", ddl, "utf8mb4", "utf8mb4_general_ci"),
	)
	str, err := dumper.getView(t.Context(), "user_view")

	assert.Nil(t, err)
	assert.Contains(t, str, "CREATE ALGORITHM=UNDEFINED")
	assert.Contains(t, str, "VIEW `user_view`")
	assert.NotContains(t, str, "DEFINER=") // skipDefiner is true by default
}

func TestMySQLDumpViewHandlingErrorWhenScanningRows(t *testing.T) {
	db, mock := getDB(t)
	dumper := getInternalMySQLInstance(db)
	mock.ExpectQuery("SHOW CREATE VIEW `user_view`").WillReturnRows(
		sqlmock.NewRows([]string{"View", "Create View", "character_set_client", "collation_connection"}).AddRow("user_view", nil, nil, nil),
	)

	_, err := dumper.getView(t.Context(), "user_view")
	assert.NotNil(t, err)
}

func Test_mySQL_dumpsViews(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Mock batch prefetch queries (no tables)
	mockPrefetchSchemas(mock)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("user_view", "VIEW"),
	)

	mock.ExpectQuery("SHOW CREATE VIEW `user_view`").WillReturnRows(
		sqlmock.NewRows([]string{"View", "Create View", "character_set_client", "collation_connection"}).AddRow(
			"user_view", "CREATE ALGORITHM=UNDEFINED DEFINER=`root`@`localhost` SQL SECURITY DEFINER VIEW `user_view` AS SELECT `id`, `name` FROM `users`", "utf8mb4", "utf8mb4_general_ci",
		),
	)

	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}),
	)

	dumper := getInternalMySQLInstance(db)

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)

	if err != nil {
		t.Error(err)
	}

	if !strings.Contains(b.String(), "DROP VIEW IF EXISTS `user_view`") {
		t.Error("View DROP statement not dumped")
	}

	if !strings.Contains(b.String(), "CREATE ALGORITHM=UNDEFINED") {
		t.Error("View not dumped")
	}

	if !strings.Contains(b.String(), "VIEW `user_view`") {
		t.Error("View name not dumped")
	}
}

func Test_mySQL_dumpsViewsIgnoresDefiners(t *testing.T) {
	db, mock := getDB(t)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}),
	)

	// Mock batch prefetch queries (no tables)
	mockPrefetchSchemas(mock)

	mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
		sqlmock.NewRows([]string{"Tables_in_database", "Table_type"}).
			AddRow("user_view", "VIEW"),
	)

	mock.ExpectQuery("SHOW CREATE VIEW `user_view`").WillReturnRows(
		sqlmock.NewRows([]string{"View", "Create View", "character_set_client", "collation_connection"}).AddRow(
			"user_view", "CREATE ALGORITHM=UNDEFINED DEFINER=`root`@`localhost` SQL SECURITY DEFINER VIEW `user_view` AS SELECT `id`, `name` FROM `users`", "utf8mb4", "utf8mb4_general_ci",
		),
	)

	mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(
		sqlmock.NewRows([]string{"Trigger", "Event", "Table", "Statement", "Timing", "Created", "sql_mode", "Definer", "character_set_client", "collation_connection", "Database Collation"}),
	)

	dumper := getInternalMySQLInstance(db)

	b := new(strings.Builder)

	err := dumper.Dump(t.Context(), b)

	if err != nil {
		t.Error(err)
	}

	if strings.Contains(b.String(), "DEFINER=") {
		t.Error("DEFINER should be stripped from view")
	}

	if !strings.Contains(b.String(), "VIEW `user_view`") {
		t.Error("View not dumped")
	}
}

func Test_mySQL_parallelDefaultValue(t *testing.T) {
	db, _ := getDB(t)
	dumper := getInternalMySQLInstance(db)

	assert.Equal(t, 0, dumper.Parallel, "Parallel should be disabled by default")
}

func Test_mySQL_parallelCanBeEnabled(t *testing.T) {
	db, _ := getDB(t)
	dumper := getInternalMySQLInstance(db)
	dumper.Parallel = 4

	assert.Equal(t, 4, dumper.Parallel, "Parallel should be configurable")
}

func stagingDumper(t *testing.T) (*Dumper, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := getDB(t)
	dumper := NewMySQLDumper(db)
	dumper.schemaCache = map[string]*TableSchema{
		"product": {
			Name:       "product",
			PrimaryKey: []string{"id"},
			Columns:    notNullColumns("id", "created_at"),
		},
		"order_line_item": {
			Name:       "order_line_item",
			PrimaryKey: []string{"id"},
			Columns: []ColumnSchema{{
				Name: "id",
			}, {
				Name:     "product_id",
				Nullable: true,
			}},
			ForeignKeys: []ForeignKeySchema{
				{
					Name:              "fk.oli.product",
					Columns:           []string{"product_id"},
					ReferencedTable:   "product",
					ReferencedColumns: []string{"id"},
				},
			},
		},
	}
	dumper.LimitMap = map[string]TableLimit{"product": {
		Rows: 100,
	}}
	return dumper, mock
}

func TestLimitStagingTableFreezesKeptRows(t *testing.T) {
	dumper, mock := stagingDumper(t)

	assert.NoError(t, dumper.computeLimitFilters(t.Context()))

	mock.ExpectExec("DROP TABLE IF EXISTS `_sw_cli_kept_product_[0-9a-f]+`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("CREATE TABLE `_sw_cli_kept_product_[0-9a-f]+` AS SELECT `id` FROM \\(SELECT `id` FROM `product` ORDER BY `created_at` DESC LIMIT 100\\)").
		WillReturnResult(sqlmock.NewResult(0, 100))

	assert.NoError(t, dumper.createLimitStagingTables(t.Context()))
	assert.NoError(t, mock.ExpectationsWereMet())

	staging := dumper.limitStagingTables["product"]
	assert.NotEmpty(t, staging)

	// Every filter now reads the frozen staging table instead of re-running LIMIT.
	assert.Equal(t, "`id` IN (SELECT `id` FROM `"+staging+"`)", dumper.limitWhere["product"])
	assert.Equal(t, "(`product_id` IS NULL OR `product_id` IN (SELECT `id` FROM `"+staging+"`))", dumper.limitWhere["order_line_item"])
}

func TestLimitStagingTableDropRemovesTable(t *testing.T) {
	dumper, mock := stagingDumper(t)
	assert.NoError(t, dumper.computeLimitFilters(t.Context()))

	mock.ExpectExec("DROP TABLE IF EXISTS `_sw_cli_kept_product_[0-9a-f]+`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("CREATE TABLE `_sw_cli_kept_product_[0-9a-f]+` AS ").WillReturnResult(sqlmock.NewResult(0, 100))
	assert.NoError(t, dumper.createLimitStagingTables(t.Context()))

	mock.ExpectExec("DROP TABLE IF EXISTS `_sw_cli_kept_product_[0-9a-f]+`").WillReturnResult(sqlmock.NewResult(0, 0))
	dumper.dropLimitStagingTables(t.Context(), dumper.limitStagingTables)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLimitStagingFailsHardWhenCreateDenied(t *testing.T) {
	dumper, mock := stagingDumper(t)
	assert.NoError(t, dumper.computeLimitFilters(t.Context()))

	mock.ExpectExec("DROP TABLE IF EXISTS `_sw_cli_kept_product_[0-9a-f]+`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("CREATE TABLE `_sw_cli_kept_product_[0-9a-f]+` AS ").WillReturnError(errors.New("CREATE command denied"))

	err := dumper.createLimitStagingTables(t.Context())
	assert.ErrorContains(t, err, "cannot create staging table for row limit on product")
	assert.ErrorContains(t, err, "CREATE and DROP privileges are required to use --limit")
	assert.NoError(t, mock.ExpectationsWereMet())

	// No staging tables are left tracked when setup fails.
	assert.Empty(t, dumper.limitStagingTables)
}

func TestStagingTableNameStaysWithinIdentifierLimit(t *testing.T) {
	longTable := strings.Repeat("a", 100)
	name := stagingTableName(longTable, "deadbeef")
	assert.LessOrEqual(t, len(name), 64)
	assert.True(t, strings.HasPrefix(name, "_sw_cli_kept_"))
	assert.True(t, strings.HasSuffix(name, "_deadbeef"))
}

func TestDumpBuildsExclusionsFromSchemaIncludingIgnoredTables(t *testing.T) {
	for _, withLimit := range []bool{false, true} {
		name := "ignored table"
		if withLimit {
			name = "ignored table with row limit"
		}
		t.Run(name, func(t *testing.T) {
			db, mock := getDB(t)
			t.Cleanup(func() { _ = db.Close() })
			dumper := NewMySQLDumper(db)
			dumper.Ignore = []string{"app"}
			if withLimit {
				dumper.LimitMap = map[string]TableLimit{"app": {
					Rows: 1,
				}}
			}
			called := false
			dumper.BuildRowExclusions = func(schemas map[string]*TableSchema) map[string]string {
				called = true
				assert.Contains(t, schemas, "app")
				return map[string]string{"app": "`app_secret` IS NOT NULL"}
			}
			mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(
				sqlmock.NewRows([]string{"table", "type"}).AddRow("app", "BASE TABLE"))
			mockPrefetchSchemas(mock)
			mock.ExpectQuery("SHOW FULL TABLES").WillReturnRows(sqlmock.NewRows([]string{"table", "type"}))
			mock.ExpectQuery("SHOW TRIGGERS").WillReturnRows(sqlmock.NewRows([]string{"trigger"}))

			var output bytes.Buffer
			assert.NoError(t, dumper.Dump(t.Context(), &output))
			assert.True(t, called)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
