package sixtainputs

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// liveDatabase makes a scratch database on the PostgreSQL the store tests use
// and returns its connection string. It skips when there is none.
func liveDatabase(t *testing.T) (connection string, admin *pgx.Conn) {
	t.Helper()

	base := strings.TrimSpace(os.Getenv("ADAPTER_TEST_DATABASE_URL"))
	if base == "" {
		t.Skip("set ADAPTER_TEST_DATABASE_URL to run the collector against a live PostgreSQL")
	}
	admin, err := pgx.Connect(t.Context(), base)
	require.NoError(t, err)
	name := fmt.Sprintf("sixta_%d", time.Now().UnixNano())
	_, err = admin.Exec(t.Context(), "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})

	parsed, err := url.Parse(base)
	require.NoError(t, err)
	parsed.Path = "/" + name

	return parsed.String(), admin
}

func exec(t *testing.T, connection, sql string) {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), connection)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), sql)
	require.NoError(t, err)
}

func TestTheSessionRefusesEveryWrite(t *testing.T) {
	connection, _ := liveDatabase(t)
	s, err := openPostgreSQL(t.Context(), connection)
	require.NoError(t, err)
	defer s.close(t.Context())

	_, rows, err := s.query(t.Context(), "SHOW default_transaction_read_only")
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"on"}}, rows, "the session is read-only by default")

	for _, write := range []string{
		"CREATE TABLE written (a int)",
		"SELECT set_config('default_transaction_read_only', 'off', false)",
		"CREATE TEMP TABLE scratch (a int)",
	} {
		_, _, err = s.query(t.Context(), write)
		if strings.HasPrefix(write, "SELECT set_config") {
			// A SELECT is allowed, but it cannot open a way to write: the
			// transaction itself is READ ONLY.
			require.NoError(t, err)
			_, _, err = s.query(t.Context(), "CREATE TABLE written (a int)")
		}
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr, write)
		assert.Equal(t, "25006", pgErr.Code, "%s: read_only_sql_transaction", write)
	}
}

func TestTheSessionHoldsTheTimeoutsItSet(t *testing.T) {
	connection, _ := liveDatabase(t)
	s, err := openPostgreSQL(t.Context(), connection)
	require.NoError(t, err)
	defer s.close(t.Context())

	_, rows, err := s.query(t.Context(), "SHOW statement_timeout")
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"10s"}}, rows)
}

func TestARefusedPasswordIsReportedWithoutIt(t *testing.T) {
	connection, _ := liveDatabase(t)
	parsed, err := url.Parse(connection)
	require.NoError(t, err)
	parsed.User = url.UserPassword("no_such_role", testPassword)
	// A server that trusts every login accepts any role name that exists, and
	// this one does not exist, so the login fails either way.
	_, err = NewPostgreSQL().Collect(t.Context(), parsed.String(), ReadHealth)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), testPassword)
	assert.NotContains(t, err.Error(), "no_such_role")
}

func TestAHealthReadOfARealDatabase(t *testing.T) {
	connection, _ := liveDatabase(t)

	in, err := NewPostgreSQL().Collect(t.Context(), connection, ReadHealth)

	require.NoError(t, err)
	settings := outputNamed(t, in, OutputSettings)
	assert.True(t, strings.HasPrefix(settings.Text, "name\tsetting\tunit\tsource\n"))
	assert.Contains(t, settings.Text, "\nshared_buffers\t")
	assert.Contains(t, settings.Text, "\nserver_version\t")
	assert.NotContains(t, settings.Text, "\nstatement_timeout\t")
	age := outputNamed(t, in, OutputTransactionIDAge)
	assert.True(t, strings.HasPrefix(age.Text, "max_datfrozenxid_age\n"))
}

func TestADigestOfARealDatabaseWithoutStatementStatistics(t *testing.T) {
	connection, _ := liveDatabase(t)
	exec(t, connection, `CREATE TABLE orders (id integer PRIMARY KEY, email text NOT NULL DEFAULT 'secret-default@example.com', total numeric(10,2));
CREATE INDEX orders_total_idx ON orders (total);
INSERT INTO orders (id, email, total) VALUES (1, 'row-value@example.com', 9.5);
ANALYZE orders`)

	in, err := NewPostgreSQL().Collect(t.Context(), connection, ReadDigest)

	require.NoError(t, err)
	ddl := outputNamed(t, in, OutputCatalogDDL).Text
	assert.Contains(t, ddl, "CREATE TABLE public.orders (id integer NOT NULL, email text NOT NULL, total numeric(10,2));")
	assert.Contains(t, ddl, "CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id);")
	assert.Contains(t, ddl, "CREATE INDEX orders_total_idx ON public.orders USING btree (total);")
	stats := outputNamed(t, in, OutputTableStats)
	assert.Contains(t, stats.Text, "\npublic\torders\t1\t")
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)

	for _, out := range in.Outputs {
		assert.NotContains(t, out.Text, "secret-default@example.com", "a default is not read")
		assert.NotContains(t, out.Text, "row-value@example.com", "no row value is read")
	}
}

func TestIndexDefinitionsOfARealDatabaseCarryNoLiteral(t *testing.T) {
	connection, _ := liveDatabase(t)
	exec(t, connection, `CREATE TABLE orders (id integer PRIMARY KEY, email text, region text, total numeric(10,2), note text);
CREATE INDEX orders_ceo_idx ON orders (id) WHERE email = 'ceo@acme.com';
CREATE INDEX orders_region_idx ON orders (COALESCE(region, 'N/A'), total DESC);
CREATE UNIQUE INDEX orders_lower_email ON orders (lower(email)) INCLUDE (note) WHERE note <> 'secret-note';
CREATE INDEX "Orders Odd ""Name""" ON orders USING hash (email);
CREATE INDEX orders_total_idx ON orders (total DESC, id) INCLUDE (region)`)

	in, err := NewPostgreSQL().Collect(t.Context(), connection, ReadDigest)

	require.NoError(t, err)
	ddl := outputNamed(t, in, OutputCatalogDDL)
	require.Equal(t, StatusOK, ddl.Status, ddl.Reason)
	for _, want := range []string{
		"CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id);",
		"CREATE INDEX orders_ceo_idx ON public.orders USING btree (id) WHERE (predicate);",
		"CREATE INDEX orders_region_idx ON public.orders USING btree ((expression), total DESC);",
		"CREATE UNIQUE INDEX orders_lower_email ON public.orders USING btree ((expression)) INCLUDE (note) WHERE (predicate);",
		`CREATE INDEX "Orders Odd ""Name""" ON public.orders USING hash (email);`,
		"CREATE INDEX orders_total_idx ON public.orders USING btree (total DESC, id) INCLUDE (region);",
	} {
		assert.Contains(t, ddl.Text, want)
	}
	for _, left := range []string{"ceo@acme.com", "N/A", "secret-note", "COALESCE", "lower(", "<>"} {
		assert.NotContains(t, ddl.Text, left, "no constant of an index leaves the database")
	}
}

func TestADigestOfARealDatabaseWithStatementStatistics(t *testing.T) {
	connection, admin := liveDatabase(t)
	var libraries string
	require.NoError(t, admin.QueryRow(t.Context(), "SHOW shared_preload_libraries").Scan(&libraries))
	if !strings.Contains(libraries, "pg_stat_statements") {
		t.Skip("the PostgreSQL under test does not preload pg_stat_statements")
	}
	exec(t, connection, `CREATE EXTENSION pg_stat_statements;
CREATE TABLE orders (id integer PRIMARY KEY, email text)`)
	conn, err := pgx.Connect(t.Context(), connection)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	for _, sql := range []string{
		"INSERT INTO orders VALUES (1, 'row-value@example.com')",
		"SELECT * FROM orders WHERE email = 'literal-value@example.com'",
		"SELECT 'my password is hunter2'",
		"CREATE ROLE sixta_literal_role PASSWORD 'hunter2'",
		"/* user_id=42 */ SELECT id FROM orders -- ceo@acme.com\nWHERE id = 7 /* trace=abc123 */",
		"SELECT email FROM orders /* application:checkout,customer:jane@example.com */ WHERE id = 8",
	} {
		_, _ = conn.Exec(t.Context(), sql)
	}

	in, err := NewPostgreSQL().Collect(t.Context(), connection, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	require.Equal(t, StatusOK, statements.Status, statements.Reason)
	assert.Contains(t, statements.Text, "INSERT INTO orders VALUES ($1, $2)")
	assert.Contains(t, statements.Text, "SELECT * FROM orders WHERE email = $1")
	assert.NotContains(t, statements.Text, "row-value@example.com")
	assert.NotContains(t, statements.Text, "literal-value@example.com")
	assert.NotContains(t, strings.ToLower(statements.Text), "password", "a statement that mentions a password is left out")
	assert.NotContains(t, statements.Text, "CREATE ROLE", "only DML is read")
	assert.Contains(t, statements.Text, "SELECT email FROM orders WHERE id = $1", "a comment is taken out and the statement stays")
	for _, comment := range []string{"/*", "*/", "--", "customer:jane", "application:checkout", "ceo@acme.com", "trace=abc123"} {
		assert.NotContains(t, statements.Text, comment, "no comment leaves the database")
	}
}
