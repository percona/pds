package sixtainputs

import (
	"context"
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// EngineMySQL is the engine id a MySQL envelope carries.
const EngineMySQL = "mysql"

// mysqlSettings are the variables a MySQL read names, and the only ones it
// selects from SHOW GLOBAL VARIABLES. None is a variable the collector's own
// session sets, and none can hold a statement, a path or a credential.
var mysqlSettings = []string{
	"version",
	"innodb_buffer_pool_size",
	"innodb_buffer_pool_instances",
	"innodb_redo_log_capacity",
	"innodb_log_file_size",
	"innodb_log_buffer_size",
	"innodb_flush_log_at_trx_commit",
	"innodb_flush_method",
	"innodb_flush_neighbors",
	"innodb_io_capacity",
	"innodb_io_capacity_max",
	"innodb_read_io_threads",
	"innodb_write_io_threads",
	"innodb_file_per_table",
	"innodb_thread_concurrency",
	"innodb_lock_wait_timeout",
	"innodb_adaptive_hash_index",
	"innodb_stats_persistent",
	"max_connections",
	"max_allowed_packet",
	"thread_cache_size",
	"table_open_cache",
	"table_definition_cache",
	"tmp_table_size",
	"max_heap_table_size",
	"sort_buffer_size",
	"join_buffer_size",
	"sync_binlog",
	"binlog_format",
	"transaction_isolation",
	"sql_mode",
	"performance_schema",
}

// systemSchemas are the schemas that belong to the server, not to the customer.
// No read selects a table, a column, an index or a statement from them.
const systemSchemas = "'mysql', 'sys', 'performance_schema', 'information_schema'"

// The statements below are every statement the MySQL collector sends. They are
// constants: nothing from the database, the work item or the network is
// interpolated into one, so none can be injected into.
var (
	mysqlSettingsSQL = "SHOW GLOBAL VARIABLES WHERE Variable_name IN ('" + strings.Join(mysqlSettings, "', '") + "')"

	innodbStatusSQL = `SHOW ENGINE INNODB STATUS`

	// mysqlTableStatsSQL reads sizes, estimated row counts and timestamps from
	// the catalog. No table is read, so no row value is.
	mysqlTableStatsSQL = `SELECT TABLE_SCHEMA AS ` + "`schema`" + `, TABLE_NAME AS ` + "`table`" + `, COALESCE(ENGINE, '') AS engine,
  COALESCE(TABLE_ROWS, 0) AS estimated_rows, COALESCE(DATA_LENGTH, 0) AS data_bytes,
  COALESCE(INDEX_LENGTH, 0) AS index_bytes, COALESCE(DATA_FREE, 0) AS free_bytes,
  COALESCE(DATE_FORMAT(CREATE_TIME, '%Y-%m-%dT%H:%i:%sZ'), '') AS created,
  COALESCE(DATE_FORMAT(UPDATE_TIME, '%Y-%m-%dT%H:%i:%sZ'), '') AS last_updated
FROM information_schema.TABLES
WHERE TABLE_TYPE = 'BASE TABLE' AND TABLE_SCHEMA NOT IN (` + systemSchemas + `)
ORDER BY TABLE_ROWS DESC, TABLE_SCHEMA, TABLE_NAME LIMIT 5000`

	// digestsAvailableSQL says whether the server keeps statement digests: the
	// performance schema is on and its digest consumer is enabled.
	digestsAvailableSQL = `SELECT IF(@@global.performance_schema = 1 AND EXISTS (
  SELECT 1 FROM performance_schema.setup_consumers WHERE NAME = 'statements_digest' AND ENABLED = 'YES'), 1, 0) AS available`

	// mysqlStatementStatsSQL reads the normalised text the performance schema
	// keeps, where every literal is already a placeholder, for the SELECT,
	// INSERT, UPDATE, DELETE and REPLACE statements, and the WITH statements that
	// wrap them. It never reads QUERY_SAMPLE_TEXT, which holds a real statement
	// with its values. A statement that mentions a password or an identity, or
	// touches the server's own schema where its accounts live, is left out.
	mysqlStatementStatsSQL = `SELECT DIGEST AS queryid, COUNT_STAR AS calls,
  ROUND(SUM_TIMER_WAIT / 1000000000, 3) AS total_ms, ROUND(AVG_TIMER_WAIT / 1000000000, 3) AS mean_ms,
  SUM_ROWS_SENT AS ` + "`rows`" + `, SUM_ROWS_EXAMINED AS rows_examined, DIGEST_TEXT AS query
FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST IS NOT NULL AND DIGEST_TEXT IS NOT NULL
  AND (SCHEMA_NAME IS NULL OR SCHEMA_NAME NOT IN (` + systemSchemas + `))
  AND DIGEST_TEXT REGEXP '^(SELECT|INSERT|UPDATE|DELETE|REPLACE|WITH) '
  AND DIGEST_TEXT NOT LIKE '%password%' AND DIGEST_TEXT NOT LIKE '%identified%' AND DIGEST_TEXT NOT LIKE '%` + "`mysql`" + `%'
ORDER BY SUM_TIMER_WAIT DESC LIMIT 200`

	// mysqlCatalogTablesSQL builds each CREATE TABLE from the catalog: column
	// names, types and NOT NULL, and nothing else. SHOW CREATE TABLE is not used,
	// because it also prints defaults, comments, generated and check expressions,
	// any of which can hold a literal.
	mysqlCatalogTablesSQL = `SELECT CONCAT('CREATE TABLE ` + "`" + `', REPLACE(c.TABLE_SCHEMA, '` + "`" + `', '` + "``" + `'), '` + "`.`" + `', REPLACE(c.TABLE_NAME, '` + "`" + `', '` + "``" + `'), '` + "` (" + `',
  GROUP_CONCAT(CONCAT('` + "`" + `', REPLACE(c.COLUMN_NAME, '` + "`" + `', '` + "``" + `'), '` + "` " + `', c.COLUMN_TYPE, IF(c.IS_NULLABLE = 'NO', ' NOT NULL', ''))
    ORDER BY c.ORDINAL_POSITION SEPARATOR ', '), ');') AS statement
FROM information_schema.COLUMNS c
JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = c.TABLE_SCHEMA AND t.TABLE_NAME = c.TABLE_NAME
WHERE t.TABLE_TYPE = 'BASE TABLE' AND c.TABLE_SCHEMA NOT IN (` + systemSchemas + `)
GROUP BY c.TABLE_SCHEMA, c.TABLE_NAME ORDER BY c.TABLE_SCHEMA, c.TABLE_NAME LIMIT 5000`

	// mysqlCatalogIndexesSQL builds each index from the catalog. A primary key is
	// an ALTER TABLE statement because it has no CREATE INDEX form, and a
	// functional key part says only that it is an expression, since the
	// expression itself can hold a literal.
	mysqlCatalogIndexesSQL = `SELECT CASE WHEN INDEX_NAME = 'PRIMARY'
  THEN CONCAT('ALTER TABLE ` + "`" + `', REPLACE(TABLE_SCHEMA, '` + "`" + `', '` + "``" + `'), '` + "`.`" + `', REPLACE(TABLE_NAME, '` + "`" + `', '` + "``" + `'), '` + "` ADD PRIMARY KEY (" + `', index_columns, ');')
  ELSE CONCAT('CREATE ', IF(NON_UNIQUE = 0, 'UNIQUE ', ''), IF(INDEX_TYPE IN ('FULLTEXT', 'SPATIAL'), CONCAT(INDEX_TYPE, ' '), ''),
    'INDEX ` + "`" + `', REPLACE(INDEX_NAME, '` + "`" + `', '` + "``" + `'), '` + "` " + `', IF(INDEX_TYPE IN ('BTREE', 'HASH'), CONCAT('USING ', INDEX_TYPE, ' '), ''),
    'ON ` + "`" + `', REPLACE(TABLE_SCHEMA, '` + "`" + `', '` + "``" + `'), '` + "`.`" + `', REPLACE(TABLE_NAME, '` + "`" + `', '` + "``" + `'), '` + "` (" + `', index_columns, ');')
  END AS statement
FROM (
  SELECT TABLE_SCHEMA, TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE,
    GROUP_CONCAT(CONCAT(COALESCE(CONCAT('` + "`" + `', REPLACE(COLUMN_NAME, '` + "`" + `', '` + "``" + `'), '` + "`" + `'), '(expression)'),
      IF(SUB_PART IS NULL, '', CONCAT('(', SUB_PART, ')')), IF(COLLATION = 'D', ' DESC', ''))
      ORDER BY SEQ_IN_INDEX SEPARATOR ', ') AS index_columns
  FROM information_schema.STATISTICS
  WHERE TABLE_SCHEMA NOT IN (` + systemSchemas + `)
  GROUP BY TABLE_SCHEMA, TABLE_NAME, INDEX_NAME, NON_UNIQUE, INDEX_TYPE
) AS keys_of_tables
ORDER BY TABLE_SCHEMA, TABLE_NAME, INDEX_NAME LIMIT 10000`
)

// MySQL collects Sixta's inputs from a MySQL database.
type MySQL struct {
	open func(ctx context.Context, connection string) (session, error)
}

// NewMySQL returns a collector that opens read-only sessions over the wire.
func NewMySQL() *MySQL { return &MySQL{open: openMySQL} }

var _ Collector = (*MySQL)(nil)

// Collect runs the statements of a read. A read with no statements opens no
// connection.
func (c *MySQL) Collect(ctx context.Context, connection string, read Read) (*Inputs, error) {
	return collect(ctx, EngineMySQL, c.open, connection, read, mysqlSteps(read))
}

func mysqlSteps(read Read) []step {
	switch read {
	case ReadHealth:
		return []step{settingsOf(mysqlSettingsSQL), innodbStatusOutput}
	case ReadDigest:
		return []step{
			settingsOf(mysqlSettingsSQL),
			plain(OutputTableStats, mysqlTableStatsSQL),
			mysqlStatementStats,
			mysqlCatalogDDL,
		}
	default:
		return nil
	}
}

// settingsOf collects the settings output under the names every engine's
// settings use, whatever SHOW calls its columns.
func settingsOf(statement string) step {
	return func(ctx context.Context, s session) (Output, error) {
		_, rows, err := s.query(ctx, statement)
		if err != nil {
			return failedOutput(ctx, OutputSettings, err)
		}

		return Output{Name: OutputSettings, Status: StatusOK, Text: table([]string{"name", "value"}, rows)}, nil
	}
}

// innodbStatusOutput reads the storage engine's status text and keeps only the lines
// of the sections it names.
func innodbStatusOutput(ctx context.Context, s session) (Output, error) {
	_, rows, err := s.query(ctx, innodbStatusSQL)
	if err != nil {
		return failedOutput(ctx, OutputInnoDBStatus, err)
	}
	var kept [][]string
	if len(rows) > 0 && len(rows[0]) > 0 {
		// The status is the last column: Type, Name, Status.
		kept = innodbStatusLines(rows[0][len(rows[0])-1])
	}

	return Output{Name: OutputInnoDBStatus, Status: StatusOK, Text: table([]string{"section", "line"}, kept)}, nil
}

// Sections of SHOW ENGINE INNODB STATUS a read keeps. The status text also holds
// a line per open transaction with the thread's query, the semaphore waits and
// the row operations, and none of those is read.
const (
	sectionTransactions = "TRANSACTIONS"
	historyListLength   = "History list length"
)

var innodbKeptSections = map[string]bool{
	"BUFFER POOL AND MEMORY": true,
	"LOG":                    true,
	"FILE I/O":               true,
}

// innodbStatusLines returns a section and line pair for each line of a kept
// section, and for the history list length, the only line kept from the
// transactions section.
func innodbStatusLines(status string) [][]string {
	lines := strings.Split(status, "\n")
	var kept [][]string
	section := ""
	for i := 0; i < len(lines); i++ {
		if name, ok := innodbSectionHeader(lines, i); ok {
			section = name
			i += 2

			continue
		}
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "":
		case section == sectionTransactions:
			if strings.HasPrefix(line, historyListLength) {
				kept = append(kept, []string{section, line})
			}
		case innodbKeptSections[section]:
			kept = append(kept, []string{section, line})
		}
	}

	return kept
}

// innodbSectionHeader recognises a section's three line header: a rule of
// dashes, the name, then another rule.
func innodbSectionHeader(lines []string, i int) (string, bool) {
	if i+2 >= len(lines) || !isRule(lines[i], '-') {
		return "", false
	}
	name := strings.TrimSpace(lines[i+1])
	if name == "" || (!isRule(lines[i+2], '-') && !isRule(lines[i+2], '=')) {
		return "", false
	}

	return name, true
}

// isRule says whether a line is three or more of one character and nothing else.
func isRule(line string, char byte) bool {
	line = strings.TrimSpace(line)

	return len(line) >= 3 && strings.Trim(line, string(char)) == ""
}

// mysqlStatementStats reads the statement digests when the server keeps them,
// and says so when it does not.
func mysqlStatementStats(ctx context.Context, s session) (Output, error) {
	unavailable := Output{
		Name: OutputStatementStats, Status: StatusUnavailable,
		Reason: "performance_schema is off or its statements_digest consumer is disabled in this database",
	}
	_, found, err := s.query(ctx, digestsAvailableSQL)
	if isMissingTable(err) {
		return unavailable, nil
	}
	if err != nil {
		return failedOutput(ctx, OutputStatementStats, err)
	}
	if len(found) == 0 || len(found[0]) == 0 || found[0][0] != "1" {
		return unavailable, nil
	}

	columns, rows, err := s.query(ctx, mysqlStatementStatsSQL)
	if isMissingTable(err) {
		return unavailable, nil
	}
	if err != nil {
		return failedOutput(ctx, OutputStatementStats, err)
	}

	return Output{Name: OutputStatementStats, Status: StatusOK, Text: table(columns, rows)}, nil
}

// isMissingTable says whether MySQL answered that a table does not exist, which
// a server without the performance schema can say.
func isMissingTable(err error) bool {
	var myErr *mysql.MySQLError

	return errors.As(err, &myErr) && myErr.Number == 1146
}

// mysqlCatalogDDL reads the CREATE TABLE statements, then the index statements,
// into one output.
func mysqlCatalogDDL(ctx context.Context, s session) (Output, error) {
	var statements [][]string
	for _, statement := range []string{mysqlCatalogTablesSQL, mysqlCatalogIndexesSQL} {
		_, rows, err := s.query(ctx, statement)
		if err != nil {
			return failedOutput(ctx, OutputCatalogDDL, err)
		}
		statements = append(statements, rows...)
	}

	return Output{Name: OutputCatalogDDL, Status: StatusOK, Text: table([]string{"statement"}, statements)}, nil
}
