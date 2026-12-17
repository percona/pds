package sixtainputs

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testPassword = "s3cr3t-admin-password"

// fakeSession answers each fixed statement with canned rows and records what it
// was asked, so a test can say exactly which statements ran.
type fakeSession struct {
	answers map[string]answer
	asked   []string
	closed  bool
}

type answer struct {
	columns []string
	rows    [][]string
	err     error
}

func (f *fakeSession) query(_ context.Context, sql string) ([]string, [][]string, error) {
	f.asked = append(f.asked, sql)
	a, ok := f.answers[sql]
	if !ok {
		return nil, nil, errors.New("no canned answer for " + sql)
	}

	return a.columns, a.rows, a.err
}

func (f *fakeSession) close(context.Context) { f.closed = true }

func newFake() *fakeSession {
	return &fakeSession{answers: map[string]answer{
		settingsSQL: {
			columns: []string{"name", "setting", "unit", "source"},
			rows:    [][]string{{"shared_buffers", "16384", "8kB", "configuration file"}, {"fsync", "on", "", "default"}},
		},
		transactionIDAgeSQL: {
			columns: []string{"max_datfrozenxid_age"},
			rows:    [][]string{{"1234567"}},
		},
		tableStatsSQL: {
			columns: []string{"schema", "table", "live"},
			rows:    [][]string{{"public", "orders", "42"}},
		},
		statementsExtensionSQL: {
			columns: []string{"installed"},
			rows:    [][]string{{"1"}},
		},
		statementStatsSQL: {
			columns: []string{"queryid", "calls", "query"},
			rows:    [][]string{{"7", "10", "SELECT * FROM orders WHERE id = $1"}},
		},
		catalogTablesSQL: {
			columns: []string{"statement"},
			rows:    [][]string{{"CREATE TABLE public.orders (id integer NOT NULL, total numeric(10,2));"}},
		},
		catalogIndexesSQL: {
			columns: []string{"statement"},
			rows:    [][]string{{"CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id);"}},
		},
	}}
}

func collectWith(t *testing.T, fake *fakeSession, read Read) (*Inputs, error) {
	t.Helper()

	c := &PostgreSQL{open: func(context.Context, string) (session, error) { return fake, nil }}

	return c.Collect(t.Context(), "postgres://admin:"+testPassword+"@db:5432/postgres", read)
}

func outputNamed(t *testing.T, in *Inputs, name string) Output {
	t.Helper()
	for _, out := range in.Outputs {
		if out.Name == name {
			return out
		}
	}
	t.Fatalf("no output named %q in %v", name, in.Outputs)

	return Output{}
}

func names(in *Inputs) []string {
	out := make([]string, 0, len(in.Outputs))
	for _, o := range in.Outputs {
		out = append(out, o.Name)
	}

	return out
}

func TestAHealthReadCollectsSettingsAndTransactionIDAge(t *testing.T) {
	fake := newFake()

	in, err := collectWith(t, fake, ReadHealth)

	require.NoError(t, err)
	assert.Equal(t, "postgresql", in.Engine)
	assert.Equal(t, ReadHealth, in.Read)
	assert.False(t, in.At.IsZero())
	assert.Equal(t, []string{OutputSettings, OutputTransactionIDAge}, names(in))
	assert.Equal(t, []string{settingsSQL, transactionIDAgeSQL}, fake.asked)
	assert.True(t, fake.closed, "the connection is closed")
}

func TestAHealthReadFormatsATableWithAHeaderRow(t *testing.T) {
	in, err := collectWith(t, newFake(), ReadHealth)

	require.NoError(t, err)
	settings := outputNamed(t, in, OutputSettings)
	assert.Equal(t, StatusOK, settings.Status)
	assert.Equal(t, "name\tsetting\tunit\tsource\nshared_buffers\t16384\t8kB\tconfiguration file\nfsync\ton\t\tdefault\n", settings.Text)
	assert.Equal(t, "max_datfrozenxid_age\n1234567\n", outputNamed(t, in, OutputTransactionIDAge).Text)
}

func TestADigestReadCollectsSettingsTableStatisticsStatementsAndDefinitions(t *testing.T) {
	fake := newFake()

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	assert.Equal(t, []string{OutputSettings, OutputTableStats, OutputStatementStats, OutputCatalogDDL}, names(in))
	assert.Equal(t, "queryid\tcalls\tquery\n7\t10\tSELECT * FROM orders WHERE id = $1\n", outputNamed(t, in, OutputStatementStats).Text)
	assert.Equal(t,
		"statement\nCREATE TABLE public.orders (id integer NOT NULL, total numeric(10,2));\nCREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id);\n",
		outputNamed(t, in, OutputCatalogDDL).Text,
		"tables come before the indexes on them")
}

func TestADiagnoseReadSelectsNothingFromTheDatabase(t *testing.T) {
	opened := false
	c := &PostgreSQL{open: func(context.Context, string) (session, error) {
		opened = true

		return newFake(), nil
	}}

	in, err := c.Collect(t.Context(), "postgres://admin:"+testPassword+"@db:5432/postgres", ReadDiagnose)

	require.NoError(t, err)
	assert.Equal(t, ReadDiagnose, in.Read)
	assert.Empty(t, in.Outputs, "diagnose inputs are metric series, built elsewhere")
	assert.False(t, opened, "no connection is opened for a read with no query")
}

func TestAnUnknownReadIsRefusedBeforeConnecting(t *testing.T) {
	opened := false
	c := &PostgreSQL{open: func(context.Context, string) (session, error) {
		opened = true

		return newFake(), nil
	}}

	_, err := c.Collect(t.Context(), "postgres://db", Read("investigate"))

	require.Error(t, err)
	assert.False(t, opened)
}

func TestMissingStatementStatisticsAreSaidInTheResultNotFailed(t *testing.T) {
	fake := newFake()
	fake.answers[statementsExtensionSQL] = answer{columns: []string{"installed"}, rows: [][]string{{"0"}}}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)
	assert.Contains(t, statements.Reason, "pg_stat_statements")
	assert.Empty(t, statements.Text)
	assert.NotContains(t, fake.asked, statementStatsSQL, "the view is not read when the extension is absent")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputSettings).Status, "the other outputs are still collected")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status)
}

func TestStatementStatisticsInstalledButNotLoadedAreUnavailable(t *testing.T) {
	fake := newFake()
	fake.answers[statementStatsSQL] = answer{err: &pgconn.PgError{Code: "55000", Message: "pg_stat_statements must be loaded via shared_preload_libraries"}}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)
	assert.Contains(t, statements.Reason, "shared_preload_libraries")
}

// The collector never creates the extension: it only reads, so a database that
// lacks the view has no statement statistics and the read carries on.
func TestAMissingStatementStatisticsViewIsNoStatisticsAndNeverAWrite(t *testing.T) {
	fake := newFake()
	fake.answers[statementStatsSQL] = answer{err: &pgconn.PgError{Code: "42P01", Message: `relation "pg_stat_statements" does not exist`}}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)
	assert.Empty(t, statements.Text)
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status)
	for _, sql := range fake.asked {
		assert.NotContains(t, strings.ToUpper(sql), "CREATE EXTENSION")
		assert.True(t, strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "SELECT"), "only reads are sent")
	}
}

func TestAFailedQueryIsOneOutputsErrorAndNeverFailsTheRead(t *testing.T) {
	fake := newFake()
	fake.answers[tableStatsSQL] = answer{err: &pgconn.PgError{
		Code: "42501", Message: `permission denied for relation orders row (secret-row-value)`, Detail: "Key (email)=(a@b.c)",
	}}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	stats := outputNamed(t, in, OutputTableStats)
	assert.Equal(t, StatusError, stats.Status)
	assert.Contains(t, stats.Reason, "42501")
	assert.NotContains(t, stats.Reason, "secret-row-value", "text from the database is never copied into a reason")
	assert.NotContains(t, stats.Reason, "a@b.c")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status, "the remaining outputs are still collected")
}

func TestACancelledReadFailsAsATimeoutNotAnOutput(t *testing.T) {
	fake := newFake()
	fake.answers[settingsSQL] = answer{err: context.DeadlineExceeded}

	in, err := collectWith(t, fake, ReadHealth)

	require.Error(t, err)
	assert.Nil(t, in)
	assert.Contains(t, err.Error(), "timed out")
}

func TestAConnectionFailureReportsASafeSentence(t *testing.T) {
	c := &PostgreSQL{open: func(context.Context, string) (session, error) {
		return nil, errors.New(`failed to connect to host=10.0.0.9 user=admin password=` + testPassword + `: dial tcp 10.0.0.9:5432: connect: connection refused`)
	}}

	_, err := c.Collect(t.Context(), "postgres://admin:"+testPassword+"@db:5432/postgres", ReadHealth)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), testPassword)
	assert.NotContains(t, err.Error(), "10.0.0.9", "the cause of a connect failure is not copied")
}

func TestARefusedLoginIsSaidAsSuch(t *testing.T) {
	c := &PostgreSQL{open: func(context.Context, string) (session, error) {
		return nil, &pgconn.PgError{Code: "28P01", Message: `password authentication failed for user "admin"`}
	}}

	_, err := c.Collect(t.Context(), "postgres://admin:"+testPassword+"@db:5432/postgres", ReadHealth)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "refused")
	assert.NotContains(t, err.Error(), testPassword)
}

func TestNoResultHoldsTheCredential(t *testing.T) {
	fake := newFake()
	in, err := collectWith(t, fake, ReadDigest)
	require.NoError(t, err)

	for _, out := range in.Outputs {
		assert.NotContains(t, out.Text, testPassword)
		assert.NotContains(t, out.Reason, testPassword)
	}
}

func TestValuesNeverCarryTabsOrLineBreaks(t *testing.T) {
	fake := newFake()
	fake.answers[statementStatsSQL] = answer{
		columns: []string{"queryid", "query"},
		rows:    [][]string{{"1", "SELECT a,\n\tb\r\nFROM orders"}},
	}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	assert.Equal(t, "queryid\tquery\n1\tSELECT a, b FROM orders\n", outputNamed(t, in, OutputStatementStats).Text)
}

func TestTheCollectorCapsWhatItReturns(t *testing.T) {
	fake := newFake()
	big := make([][]string, 0, 400)
	for range 400 {
		big = append(big, []string{strings.Repeat("x", 1000)})
	}
	fake.answers[catalogTablesSQL] = answer{columns: []string{"statement"}, rows: big}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	ddl := outputNamed(t, in, OutputCatalogDDL)
	assert.True(t, ddl.Truncated)
	assert.LessOrEqual(t, len(ddl.Text), MaxOutputBytes)
}

var (
	identifier = regexp.MustCompile(`^[a-z_]+$`)
	literals   = regexp.MustCompile(`'[^']*'`)
)

func TestTheSettingsAreTheFixedFortyOne(t *testing.T) {
	assert.Len(t, postgresSettings, 41)
	seen := map[string]bool{}
	for _, name := range postgresSettings {
		assert.Regexp(t, identifier, name, "a name is interpolated into the query, so it is plain")
		assert.False(t, seen[name], "%s is listed twice", name)
		seen[name] = true
	}
	for _, overridden := range []string{"statement_timeout", "lock_timeout", "default_transaction_read_only", "idle_in_transaction_session_timeout"} {
		assert.False(t, seen[overridden], "%s is set by the collector's own session, so its value would not be the database's", overridden)
	}
	assert.Contains(t, settingsSQL, "'shared_buffers'")
}

// TestEveryStatementIsAFixedReadOnlySelect is the guard on what the collector
// can ask a database. The statements are constants: none takes a value from
// outside this package, so none can be injected into.
func TestEveryStatementIsAFixedReadOnlySelect(t *testing.T) {
	for name, sql := range map[string]string{
		"settings": settingsSQL, "transaction id age": transactionIDAgeSQL, "table stats": tableStatsSQL,
		"extension": statementsExtensionSQL, "statements": statementStatsSQL,
		"tables": catalogTablesSQL, "indexes": catalogIndexesSQL,
	} {
		trimmed := strings.TrimSpace(sql)
		assert.True(t, strings.HasPrefix(strings.ToUpper(trimmed), "SELECT"), name)
		assert.NotContains(t, literals.ReplaceAllString(trimmed, "''"), ";", "%s is one statement", name)
		assert.NotContains(t, trimmed, "$1", "%s takes no parameter", name)
	}
}

func TestStatementStatisticsAreTopLevelDMLWithoutPasswordsLimitedToTwoHundred(t *testing.T) {
	assert.Contains(t, statementStatsSQL, "toplevel")
	assert.Contains(t, statementStatsSQL, "password")
	assert.Contains(t, statementStatsSQL, "LIMIT 200")
	assert.Contains(t, statementStatsSQL, "ORDER BY total_exec_time DESC")
	assert.Contains(t, statementStatsSQL, "(select|insert|update|delete|merge|with)")
}

func TestIndexDefinitionsAreBuiltFromTheCatalogAndNeverPrintAnExpressionOrAPredicate(t *testing.T) {
	assert.NotContains(t, catalogIndexesSQL, "pg_get_indexdef", "it prints partial index predicates and expression constants")
	assert.NotContains(t, catalogIndexesSQL, "pg_get_expr")
	assert.NotContains(t, catalogIndexesSQL, "indexprs")
	assert.NotContains(t, catalogIndexesSQL, "pg_get_", "no catalog function prints an expression")
	assert.Contains(t, catalogIndexesSQL, "(expression)")
	assert.Contains(t, catalogIndexesSQL, "WHERE (predicate)")
}

func TestDefinitionsCarryNoDefaultsAndNoOtherObjects(t *testing.T) {
	assert.NotContains(t, catalogTablesSQL, "pg_get_expr", "a default's expression is not read")
	assert.NotContains(t, catalogTablesSQL, "pg_attrdef")
	assert.NotContains(t, catalogTablesSQL, "pg_proc")
	assert.NotContains(t, catalogTablesSQL, "pg_trigger")
	assert.NotContains(t, catalogTablesSQL, "pg_views")
}

// TestEveryStatementRunsInTheOrderTheReadNames pins the digest's queries, so a
// new statement cannot slip in unnamed.
func TestADigestAsksExactlyTheFixedStatements(t *testing.T) {
	fake := newFake()

	_, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	assert.Equal(t, []string{
		settingsSQL, tableStatsSQL, statementsExtensionSQL, statementStatsSQL, catalogTablesSQL, catalogIndexesSQL,
	}, fake.asked)
}
