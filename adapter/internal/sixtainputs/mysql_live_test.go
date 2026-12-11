package sixtainputs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// liveMySQL makes a scratch schema on the MySQL named by ADAPTER_TEST_MYSQL_URL,
// an administrator's mysql:// address with no schema, and returns the address of
// the schema and of the server. It skips when there is none.
func liveMySQL(t *testing.T) (schemaURI, serverURI string) {
	t.Helper()

	base := strings.TrimSpace(os.Getenv("ADAPTER_TEST_MYSQL_URL"))
	if base == "" {
		t.Skip("set ADAPTER_TEST_MYSQL_URL to run the collector against a live MySQL")
	}
	name := fmt.Sprintf("sixta_%d", time.Now().UnixNano())
	mysqlExec(t, base, "CREATE DATABASE "+name)
	t.Cleanup(func() { mysqlExec(t, base, "DROP DATABASE IF EXISTS "+name) })

	parsed, err := url.Parse(base)
	require.NoError(t, err)
	parsed.Path = "/" + name

	return parsed.String(), base
}

// mysqlExec runs statements as the administrator in an ordinary, writable
// session, which is how a test makes the database the collector reads.
func mysqlExec(t *testing.T, uri string, statements ...string) {
	t.Helper()

	parsed, err := url.Parse(uri)
	require.NoError(t, err)
	password, _ := parsed.User.Password()
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = parsed.User.Username(), password, "tcp", parsed.Host
	cfg.DBName = strings.TrimPrefix(parsed.Path, "/")
	connector, err := mysql.NewConnector(cfg)
	require.NoError(t, err)
	db := sql.OpenDB(connector)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	// A cleanup runs after the test's own context is cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, statement := range statements {
		_, err = db.ExecContext(ctx, statement)
		require.NoError(t, err, statement)
	}
}

func TestTheMySQLSessionRefusesEveryWrite(t *testing.T) {
	schema, _ := liveMySQL(t)
	mysqlExec(t, schema, "CREATE TABLE existing (a int PRIMARY KEY)")
	s, err := openMySQL(t.Context(), schema)
	require.NoError(t, err)
	defer s.close(t.Context())

	_, rows, err := s.query(t.Context(), "SELECT @@session.transaction_read_only")
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"1"}}, rows, "the session is read-only by default")

	for _, write := range []string{
		"CREATE TABLE written (a int)",
		"INSERT INTO existing VALUES (1)",
		"DROP TABLE existing",
		"ALTER TABLE existing ADD COLUMN b int",
		"CREATE USER sixta_intruder IDENTIFIED BY 'x'",
	} {
		_, _, err = s.query(t.Context(), write)
		var mysqlErr *mysql.MySQLError
		require.ErrorAs(t, err, &mysqlErr, write)
		assert.EqualValues(t, 1792, mysqlErr.Number, "%s: ER_CANT_EXECUTE_IN_READ_ONLY_TRANSACTION", write)
	}

	// Even a session that has left read-only mode refuses a write, because each
	// statement runs in a transaction that was started READ ONLY. A DDL
	// statement commits that transaction first, so only the session's default
	// guards it, and the statements the collector sends are never DDL.
	_, _, err = s.query(t.Context(), "SET SESSION TRANSACTION READ WRITE")
	require.NoError(t, err)
	_, rows, err = s.query(t.Context(), "SELECT @@session.transaction_read_only")
	require.NoError(t, err)
	require.Equal(t, [][]string{{"0"}}, rows, "the session default is now writable")
	_, _, err = s.query(t.Context(), "INSERT INTO existing VALUES (1)")
	var mysqlErr *mysql.MySQLError
	require.ErrorAs(t, err, &mysqlErr)
	assert.EqualValues(t, 1792, mysqlErr.Number)
}

func TestTheMySQLSessionHoldsTheLimitsItSet(t *testing.T) {
	schema, _ := liveMySQL(t)
	s, err := openMySQL(t.Context(), schema)
	require.NoError(t, err)
	defer s.close(t.Context())

	_, rows, err := s.query(t.Context(),
		"SELECT @@session.max_execution_time, @@session.lock_wait_timeout, @@session.time_zone, @@session.group_concat_max_len")
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"10000", "2", "+00:00", "1048576"}}, rows)
}

func TestARefusedMySQLPasswordIsReportedWithoutIt(t *testing.T) {
	schema, _ := liveMySQL(t)
	parsed, err := url.Parse(schema)
	require.NoError(t, err)
	parsed.User = url.UserPassword("no_such_user", testPassword)

	_, err = NewMySQL().Collect(t.Context(), parsed.String(), ReadHealth)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "refused")
	assert.NotContains(t, err.Error(), testPassword)
	assert.NotContains(t, err.Error(), "no_such_user")
}

func TestAMySQLHealthReadOfARealDatabase(t *testing.T) {
	schema, _ := liveMySQL(t)

	in, err := NewMySQL().Collect(t.Context(), schema, ReadHealth)

	require.NoError(t, err)
	settings := outputNamed(t, in, OutputSettings)
	require.Equal(t, StatusOK, settings.Status, settings.Reason)
	assert.True(t, strings.HasPrefix(settings.Text, "name\tvalue\n"))
	assert.Contains(t, settings.Text, "\ninnodb_buffer_pool_size\t")
	assert.Contains(t, settings.Text, "\nmax_connections\t")
	assert.Contains(t, settings.Text, "\nversion\t")
	assert.NotContains(t, settings.Text, "\nmax_execution_time\t")
	status := outputNamed(t, in, OutputInnoDBStatus)
	require.Equal(t, StatusOK, status.Status, status.Reason)
	assert.True(t, strings.HasPrefix(status.Text, "section\tline\n"))
	assert.Contains(t, status.Text, "\nTRANSACTIONS\tHistory list length ")
	assert.Contains(t, status.Text, "\nBUFFER POOL AND MEMORY\t")
	assert.Contains(t, status.Text, "\nLOG\t")
	assert.Contains(t, status.Text, "\nFILE I/O\t")
	for _, left := range []string{"TRANSACTION ", "MySQL thread id", "SEMAPHORES", "ROW OPERATIONS"} {
		assert.NotContains(t, status.Text, left)
	}
}

func TestAMySQLDigestOfARealDatabaseCarriesNoValueAndNoDefault(t *testing.T) {
	schema, server := liveMySQL(t)
	mysqlExec(t, schema,
		"CREATE TABLE orders (id int NOT NULL PRIMARY KEY, email varchar(100) NOT NULL DEFAULT 'secret-default@example.com' COMMENT 'secret-comment', total decimal(10,2), "+
			"status enum('open','secret-status') NOT NULL DEFAULT 'open', tags set('vip','ceo@acme.com'), qty int unsigned, INDEX orders_total_idx (total DESC), UNIQUE KEY orders_email_prefix (email(20)), CONSTRAINT total_positive CHECK (total < 424242))",
		"CREATE VIEW open_orders AS SELECT id FROM orders",
		"CREATE TRIGGER orders_secret_trigger BEFORE INSERT ON orders FOR EACH ROW SET NEW.email = 'trigger-secret@example.com'",
		"INSERT INTO orders (id, email, total) VALUES (1, 'row-value@example.com', 9.5)",
		"SELECT * FROM orders WHERE email = 'literal-value@example.com'",
		"SELECT 'my password is hunter2'",
		"CREATE USER sixta_literal_user IDENTIFIED BY 'hunter2'",
		"SELECT user FROM mysql.user WHERE user = 'sixta_literal_user'",
		"ANALYZE TABLE orders",
	)
	t.Cleanup(func() { mysqlExec(t, server, "DROP USER IF EXISTS sixta_literal_user") })

	in, err := NewMySQL().Collect(t.Context(), server, ReadDigest)

	require.NoError(t, err)
	ddl := outputNamed(t, in, OutputCatalogDDL)
	require.Equal(t, StatusOK, ddl.Status, ddl.Reason)
	schemaName := strings.TrimPrefix(strings.TrimPrefix(schema, server), "/")
	assert.Contains(t, ddl.Text, "CREATE TABLE `"+schemaName+"`.`orders` (`id` int NOT NULL, `email` varchar(100) NOT NULL, `total` decimal(10,2), `status` enum NOT NULL, `tags` set, `qty` int unsigned);")
	assert.Contains(t, ddl.Text, "ALTER TABLE `"+schemaName+"`.`orders` ADD PRIMARY KEY (`id`);")
	assert.Contains(t, ddl.Text, "CREATE INDEX `orders_total_idx` USING BTREE ON `"+schemaName+"`.`orders` (`total` DESC);")
	assert.Contains(t, ddl.Text, "CREATE UNIQUE INDEX `orders_email_prefix` USING BTREE ON `"+schemaName+"`.`orders` (`email`(20));")
	for _, left := range []string{"secret-default", "secret-comment", "424242", "secret-status", "ceo@acme.com", "trigger-secret", "open_orders", "TRIGGER", "VIEW"} {
		assert.NotContains(t, ddl.Text, left, "defaults, comments, checks, views and triggers are not read")
	}

	stats := outputNamed(t, in, OutputTableStats)
	require.Equal(t, StatusOK, stats.Status, stats.Reason)
	assert.Contains(t, stats.Text, "\n"+schemaName+"\torders\t")
	assert.NotContains(t, stats.Text, "row-value@example.com")

	statements := outputNamed(t, in, OutputStatementStats)
	require.Equal(t, StatusOK, statements.Status, statements.Reason)
	assert.Contains(t, statements.Text, "INSERT INTO `orders`")
	assert.Contains(t, statements.Text, "SELECT * FROM `orders` WHERE `email` = ?")
	assert.NotContains(t, statements.Text, "row-value@example.com")
	assert.NotContains(t, statements.Text, "literal-value@example.com")
	assert.NotContains(t, strings.ToLower(statements.Text), "password", "a statement that mentions a password is left out")
	assert.NotContains(t, strings.ToLower(statements.Text), "hunter2")
	assert.NotContains(t, statements.Text, "CREATE USER", "only DML is read")
	assert.NotContains(t, statements.Text, "`mysql`", "a statement on the user tables is left out")
	assert.True(t, strings.HasPrefix(statements.Text, "queryid\tcalls\ttotal_ms\tmean_ms\trows\trows_examined\tquery\n"))

	for _, out := range in.Outputs {
		assert.NotContains(t, out.Text, "hunter2")
		assert.NotContains(t, out.Text, "sixta_literal_user")
	}
}

func TestAMySQLReadWithPerformanceSchemaDigestsOffSaysSo(t *testing.T) {
	schema, server := liveMySQL(t)
	_ = schema
	mysqlExec(t, server, "UPDATE performance_schema.setup_consumers SET ENABLED = 'NO' WHERE NAME = 'statements_digest'")
	t.Cleanup(func() {
		mysqlExec(t, server, "UPDATE performance_schema.setup_consumers SET ENABLED = 'YES' WHERE NAME = 'statements_digest'")
	})

	in, err := NewMySQL().Collect(t.Context(), server, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)
	assert.Contains(t, statements.Reason, "statements_digest")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status)
}

func TestAMySQLURIThatCannotBeReachedIsASafeError(t *testing.T) {
	_, err := NewMySQL().Collect(t.Context(), "mysql://admin:"+testPassword+"@127.0.0.1:1", ReadHealth)

	require.Error(t, err)
	assert.False(t, errors.Is(err, errBadConnection))
	assert.NotContains(t, err.Error(), testPassword)
	assert.NotContains(t, err.Error(), "127.0.0.1")
}
