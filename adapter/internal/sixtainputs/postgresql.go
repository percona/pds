package sixtainputs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// EnginePostgreSQL is the engine id a PostgreSQL envelope carries.
const EnginePostgreSQL = "postgresql"

// postgresSettings are the settings a PostgreSQL read names, and the only
// pg_settings rows it selects. None is a setting the collector's own session
// overrides, so each value is the database's. A setting that holds a
// credential, such as a connection string, is never on the list.
var postgresSettings = []string{
	"server_version",
	"shared_buffers",
	"work_mem",
	"maintenance_work_mem",
	"effective_cache_size",
	"max_connections",
	"wal_buffers",
	"min_wal_size",
	"max_wal_size",
	"checkpoint_timeout",
	"checkpoint_completion_target",
	"random_page_cost",
	"seq_page_cost",
	"effective_io_concurrency",
	"max_worker_processes",
	"max_parallel_workers",
	"max_parallel_workers_per_gather",
	"max_parallel_maintenance_workers",
	"default_statistics_target",
	"autovacuum",
	"autovacuum_max_workers",
	"autovacuum_naptime",
	"autovacuum_vacuum_scale_factor",
	"autovacuum_vacuum_threshold",
	"autovacuum_analyze_scale_factor",
	"autovacuum_analyze_threshold",
	"autovacuum_vacuum_cost_limit",
	"autovacuum_vacuum_cost_delay",
	"autovacuum_freeze_max_age",
	"vacuum_freeze_min_age",
	"vacuum_freeze_table_age",
	"wal_level",
	"synchronous_commit",
	"fsync",
	"full_page_writes",
	"huge_pages",
	"jit",
	"track_io_timing",
	"max_wal_senders",
	"max_replication_slots",
	"shared_preload_libraries",
}

// The statements below are every statement the PostgreSQL collector sends. They
// are constants: nothing from the database, the work item or the network is
// interpolated into one, so none can be injected into. Every column is cast to
// text so a row's values come back as text whatever their type.
var (
	settingsSQL = "SELECT name::text, setting::text, COALESCE(unit, '')::text AS unit, source::text FROM pg_settings WHERE name IN ('" +
		strings.Join(postgresSettings, "', '") + "') ORDER BY name"

	transactionIDAgeSQL = `SELECT COALESCE(max(age(datfrozenxid)), 0)::text AS max_datfrozenxid_age FROM pg_database`

	tableStatsSQL = `SELECT schemaname::text AS schema, relname::text AS "table",
  n_live_tup::text AS live_rows, n_dead_tup::text AS dead_rows, n_mod_since_analyze::text AS modified_since_analyze,
  seq_scan::text AS seq_scans, COALESCE(idx_scan, 0)::text AS index_scans,
  n_tup_ins::text AS inserts, n_tup_upd::text AS updates, n_tup_del::text AS deletes,
  COALESCE(to_char(last_vacuum AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS last_vacuum,
  COALESCE(to_char(last_autovacuum AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS last_autovacuum,
  COALESCE(to_char(last_analyze AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS last_analyze,
  COALESCE(to_char(last_autoanalyze AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS last_autoanalyze
FROM pg_stat_user_tables ORDER BY n_live_tup DESC, schemaname, relname LIMIT 5000`

	statementsExtensionSQL = `SELECT count(*)::text AS installed FROM pg_extension WHERE extname = 'pg_stat_statements'`

	// statementStatsSQL reads the normalised text pg_stat_statements keeps, where
	// every constant is already a placeholder, for this database's top level
	// SELECT, INSERT, UPDATE, DELETE and MERGE statements, and for the WITH
	// statements that wrap them. A statement that mentions a password is left out.
	// The text comes back with its line breaks, which tell where a line comment
	// ends: statementStats takes the comments out before the lines are joined.
	statementStatsSQL = `SELECT queryid::text AS queryid, calls::text AS calls,
  round(total_exec_time::numeric, 3)::text AS total_ms, round(mean_exec_time::numeric, 3)::text AS mean_ms,
  rows::text AS rows, query::text AS query
FROM pg_stat_statements
WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
  AND toplevel
  AND query ~* '^\s*(select|insert|update|delete|merge|with)\M'
  AND query !~* 'password'
ORDER BY total_exec_time DESC LIMIT 200`

	// catalogTablesSQL builds each CREATE TABLE from the catalog: column names,
	// types and NOT NULL, and nothing else. No default, generated expression,
	// check constraint or comment is read, so no literal rides along.
	catalogTablesSQL = `SELECT format('CREATE TABLE %I.%I (%s);', n.nspname, c.relname,
  string_agg(format('%I %s%s', a.attname, format_type(a.atttypid, a.atttypmod),
    CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE '' END), ', ' ORDER BY a.attnum)) AS statement
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
WHERE c.relkind IN ('r', 'p') AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
GROUP BY n.nspname, c.relname ORDER BY n.nspname, c.relname LIMIT 5000`

	// catalogIndexesSQL builds each CREATE INDEX from pg_index and pg_attribute:
	// the method, uniqueness, key columns with their sort direction, and included
	// columns. pg_get_indexdef is not used, because it prints an expression key
	// part and a partial index's predicate, and either can hold a constant. Those
	// say only that they are there, as "(expression)" and "WHERE (predicate)".
	catalogIndexesSQL = `SELECT format('CREATE %sINDEX %I ON %I.%I USING %s (%s)%s%s;',
  CASE WHEN i.indisunique THEN 'UNIQUE ' ELSE '' END, ic.relname, n.nspname, c.relname, am.amname,
  parts.key_columns,
  CASE WHEN parts.include_columns IS NULL THEN '' ELSE ' INCLUDE (' || parts.include_columns || ')' END,
  CASE WHEN i.indpred IS NULL THEN '' ELSE ' WHERE (predicate)' END) AS statement
FROM pg_index i
JOIN pg_class ic ON ic.oid = i.indexrelid
JOIN pg_class c ON c.oid = i.indrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_am am ON am.oid = ic.relam
CROSS JOIN LATERAL (
  SELECT
    string_agg(CASE WHEN k.attnum = 0 THEN '(expression)' ELSE quote_ident(a.attname::text) END ||
      CASE WHEN (k.options & 1) = 1 THEN ' DESC' ELSE '' END, ', ' ORDER BY k.position) FILTER (WHERE k.position <= i.indnkeyatts) AS key_columns,
    string_agg(quote_ident(a.attname::text), ', ' ORDER BY k.position) FILTER (WHERE k.position > i.indnkeyatts AND k.attnum <> 0) AS include_columns
  FROM unnest(i.indkey::int2[], i.indoption::int2[]) WITH ORDINALITY AS k(attnum, options, position)
  LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
) AS parts
WHERE c.relkind IN ('r', 'p') AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
ORDER BY n.nspname, c.relname, i.indexrelid LIMIT 10000`
)

// session runs the collector's fixed statements. It is the seam a test fakes,
// and the only place a statement leaves the package.
type session interface {
	// query runs one statement in a read-only transaction and returns its column
	// names and its rows as text. A NULL is the empty string.
	query(ctx context.Context, sql string) (columns []string, rows [][]string, err error)
	close(ctx context.Context)
}

// PostgreSQL collects Sixta's inputs from a PostgreSQL database.
type PostgreSQL struct {
	open func(ctx context.Context, connection string) (session, error)
}

// NewPostgreSQL returns a collector that opens read-only sessions over the wire.
func NewPostgreSQL() *PostgreSQL { return &PostgreSQL{open: openPostgreSQL} }

var _ Collector = (*PostgreSQL)(nil)

// Collect runs the statements of a read. A read with no statements opens no
// connection.
func (c *PostgreSQL) Collect(ctx context.Context, connection string, read Read) (*Inputs, error) {
	return collect(ctx, EnginePostgreSQL, c.open, connection, read, postgresSteps(read))
}

// step collects one output.
type step func(ctx context.Context, s session) (Output, error)

func postgresSteps(read Read) []step {
	switch read {
	case ReadHealth:
		return []step{
			plain(OutputSettings, settingsSQL),
			plain(OutputTransactionIDAge, transactionIDAgeSQL),
		}
	case ReadDigest:
		return []step{
			plain(OutputSettings, settingsSQL),
			plain(OutputTableStats, tableStatsSQL),
			statementStats,
			catalogDDL,
		}
	default:
		return nil
	}
}

// plain collects an output from one statement.
func plain(name, sql string) step {
	return func(ctx context.Context, s session) (Output, error) {
		columns, rows, err := s.query(ctx, sql)
		if err != nil {
			return failedOutput(ctx, name, err)
		}

		return Output{Name: name, Status: StatusOK, Text: table(columns, rows)}, nil
	}
}

// statementStats reads pg_stat_statements when the database has it, and says so
// when it does not.
func statementStats(ctx context.Context, s session) (Output, error) {
	_, found, err := s.query(ctx, statementsExtensionSQL)
	if err != nil {
		return failedOutput(ctx, OutputStatementStats, err)
	}
	if len(found) == 0 || len(found[0]) == 0 || found[0][0] == "0" {
		return Output{
			Name: OutputStatementStats, Status: StatusUnavailable,
			Reason: "the pg_stat_statements extension is not installed in this database",
		}, nil
	}

	columns, rows, err := s.query(ctx, statementStatsSQL)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == notLoadedCode {
		return Output{
			Name: OutputStatementStats, Status: StatusUnavailable,
			Reason: "the pg_stat_statements extension is installed but not in shared_preload_libraries",
		}, nil
	}
	if errors.As(err, &pgErr) && pgErr.Code == missingViewCode {
		return Output{
			Name: OutputStatementStats, Status: StatusUnavailable,
			Reason: "the pg_stat_statements view does not exist in this database",
		}, nil
	}
	if err != nil {
		return failedOutput(ctx, OutputStatementStats, err)
	}

	return Output{Name: OutputStatementStats, Status: StatusOK, Text: table(columns, withoutComments(columns, rows))}, nil
}

// withoutComments strips the comments out of the query column of statement
// rows and drops a row whose text could not be scanned.
func withoutComments(columns []string, rows [][]string) [][]string {
	at := slices.Index(columns, "query")
	if at < 0 {
		return rows
	}

	kept := make([][]string, 0, len(rows))
	for _, row := range rows {
		if at < len(row) {
			text, ok := stripSQLComments(row[at])
			if !ok {
				continue
			}
			row = slices.Clone(row)
			row[at] = text
		}
		kept = append(kept, row)
	}

	return kept
}

// catalogDDL reads the CREATE TABLE statements, then the CREATE INDEX
// statements, into one output.
func catalogDDL(ctx context.Context, s session) (Output, error) {
	var statements [][]string
	for _, sql := range []string{catalogTablesSQL, catalogIndexesSQL} {
		_, rows, err := s.query(ctx, sql)
		if err != nil {
			return failedOutput(ctx, OutputCatalogDDL, err)
		}
		statements = append(statements, rows...)
	}

	return Output{Name: OutputCatalogDDL, Status: StatusOK, Text: table([]string{"statement"}, statements)}, nil
}

// notLoadedCode is SQLSTATE 55000, which the statement statistics view answers
// when the extension exists but its library was never preloaded.
const notLoadedCode = "55000"

// missingViewCode is SQLSTATE 42P01. The collector only reads and never creates
// the extension, so a database without the view has no statement statistics.
const missingViewCode = "42P01"

// failedOutput turns a query's failure into its output's status. A cancelled
// or expired context ends the whole read instead. The reason is a fixed sentence
// and the error code: the database's own message can quote a row or a name.
func failedOutput(ctx context.Context, name string, err error) (Output, error) {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return Output{}, errTimedOut
	}

	return Output{Name: name, Status: StatusError, Reason: "the query failed with " + failureCode(err)}, nil
}

// failureCode names a failure by the code its engine gave it, never by its
// message.
func failureCode(err error) string {
	var pgErr *pgconn.PgError
	var myErr *mysql.MySQLError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code != "":
		return "SQLSTATE " + pgErr.Code
	case errors.As(err, &myErr):
		return fmt.Sprintf("MySQL error %d", myErr.Number)
	default:
		return "SQLSTATE unknown"
	}
}

var errTimedOut = errors.New("the read of the database timed out")

// connectError is what a failure to open a session is reported as. The cause is
// not copied: it can name the host, the user and the address of the connection.
func connectError(err error) error {
	var pgErr *pgconn.PgError
	var myErr *mysql.MySQLError
	switch {
	case errors.Is(err, errBadConnection):
		return errBadConnection
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return errTimedOut
	case errors.As(err, &pgErr) && (pgErr.Code == "28P01" || pgErr.Code == "28000"):
		return errors.New("the database refused the admin credentials")
	case errors.As(err, &pgErr):
		return fmt.Errorf("the database refused the connection with SQLSTATE %s", pgErr.Code)
	case errors.As(err, &myErr) && (myErr.Number == 1045 || myErr.Number == 1044):
		return errors.New("the database refused the admin credentials")
	case errors.As(err, &myErr):
		return fmt.Errorf("the database refused the connection with MySQL error %d", myErr.Number)
	default:
		return errors.New("the database could not be reached")
	}
}

var errBadConnection = errors.New("the database's connection string is not valid")

// table renders rows as tabular text: a header row, then a line per row, with
// tabs between values. Whitespace inside a value is collapsed to one space, so
// a value cannot break the table.
func table(columns []string, rows [][]string) string {
	var b strings.Builder
	line := func(values []string) {
		for i, value := range values {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(strings.Join(strings.Fields(value), " "))
		}
		b.WriteByte('\n')
	}
	line(columns)
	for _, row := range rows {
		line(row)
	}

	return b.String()
}
