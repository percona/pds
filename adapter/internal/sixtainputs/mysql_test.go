package sixtainputs

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// innodbStatus is what SHOW ENGINE INNODB STATUS answers, cut to the sections
// the collector reads and the ones it must leave out. The transaction lines
// quote a thread's query.
const innodbStatus = `
=====================================
2026-12-09 12:00:00 0x7f INNODB MONITOR OUTPUT
=====================================
Per second averages calculated from the last 12 seconds
-----------------
BACKGROUND THREAD
-----------------
srv_master_thread loops: 3 srv_active, 0 srv_shutdown, 9 srv_idle
----------
SEMAPHORES
----------
OS WAIT ARRAY INFO: reservation count 5
--Thread 140 has waited at row0sel.cc line 1 for 0.00 seconds the semaphore: secret-semaphore-detail
------------
TRANSACTIONS
------------
Trx id counter 4242
Purge done for trx's n:o < 4240 undo n:o < 0 state: running but idle
History list length 17
LIST OF TRANSACTIONS FOR EACH SESSION:
---TRANSACTION 4241, ACTIVE 3 sec
MySQL thread id 9, OS thread handle 123, query id 55 10.0.0.7 appuser executing
SELECT * FROM orders WHERE email = 'row-value@example.com'
--------
FILE I/O
--------
I/O thread 0 state: waiting for completed aio requests (insert buffer thread)
Pending normal aio reads: [0, 0] , aio writes: [0, 0] ,
-------------------------------------
INSERT BUFFER AND ADAPTIVE HASH INDEX
-------------------------------------
Ibuf: size 1, free list len 0, seg size 2, 0 merges
---
LOG
---
Log sequence number          1000
Log flushed up to            1000
Last checkpoint at           900
----------------------
BUFFER POOL AND MEMORY
----------------------
Total large memory allocated 137428992
Buffer pool size   8192
Free buffers       7000
Buffer pool hit rate 1000 / 1000
--------------
ROW OPERATIONS
--------------
0 queries inside InnoDB, 0 queries in queue
----------------------------
END OF INNODB MONITOR OUTPUT
============================
`

func newMySQLFake() *fakeSession {
	return &fakeSession{answers: map[string]answer{
		mysqlSettingsSQL: {
			columns: []string{"Variable_name", "Value"},
			rows:    [][]string{{"innodb_buffer_pool_size", "134217728"}, {"max_connections", "151"}},
		},
		innodbStatusSQL: {
			columns: []string{"Type", "Name", "Status"},
			rows:    [][]string{{"InnoDB", "", innodbStatus}},
		},
		mysqlTableStatsSQL: {
			columns: []string{"schema", "table", "estimated_rows"},
			rows:    [][]string{{"shop", "orders", "42"}},
		},
		digestsAvailableSQL: {
			columns: []string{"available"},
			rows:    [][]string{{"1"}},
		},
		mysqlStatementStatsSQL: {
			columns: []string{"queryid", "calls", "query"},
			rows:    [][]string{{"abc", "10", "SELECT * FROM `orders` WHERE `id` = ?"}},
		},
		mysqlCatalogTablesSQL: {
			columns: []string{"statement"},
			rows:    [][]string{{"CREATE TABLE `shop`.`orders` (`id` int NOT NULL, `total` decimal(10,2));"}},
		},
		mysqlCatalogIndexesSQL: {
			columns: []string{"statement"},
			rows:    [][]string{{"ALTER TABLE `shop`.`orders` ADD PRIMARY KEY (`id`);"}},
		},
	}}
}

const mysqlTestURI = "mysql://admin:" + testPassword + "@db:3306"

func collectMySQLWith(t *testing.T, fake *fakeSession, read Read) (*Inputs, error) {
	t.Helper()

	c := &MySQL{open: func(context.Context, string) (session, error) { return fake, nil }}

	return c.Collect(t.Context(), mysqlTestURI, read)
}

func TestAMySQLHealthReadCollectsSettingsAndInnoDBStatus(t *testing.T) {
	fake := newMySQLFake()

	in, err := collectMySQLWith(t, fake, ReadHealth)

	require.NoError(t, err)
	assert.Equal(t, "mysql", in.Engine)
	assert.Equal(t, ReadHealth, in.Read)
	assert.False(t, in.At.IsZero())
	assert.Equal(t, []string{OutputSettings, OutputInnoDBStatus}, names(in))
	assert.Equal(t, []string{mysqlSettingsSQL, innodbStatusSQL}, fake.asked)
	assert.True(t, fake.closed, "the connection is closed")
	assert.Equal(t, "name\tvalue\ninnodb_buffer_pool_size\t134217728\nmax_connections\t151\n",
		outputNamed(t, in, OutputSettings).Text, "SHOW's column names become the names every engine's settings use")
}

func TestInnoDBStatusKeepsOnlyTheNamedSectionsAndTheHistoryListLength(t *testing.T) {
	in, err := collectMySQLWith(t, newMySQLFake(), ReadHealth)

	require.NoError(t, err)
	status := outputNamed(t, in, OutputInnoDBStatus)
	assert.Equal(t, StatusOK, status.Status)
	assert.Equal(t, "section\tline\n"+
		"TRANSACTIONS\tHistory list length 17\n"+
		"FILE I/O\tI/O thread 0 state: waiting for completed aio requests (insert buffer thread)\n"+
		"FILE I/O\tPending normal aio reads: [0, 0] , aio writes: [0, 0] ,\n"+
		"LOG\tLog sequence number 1000\n"+
		"LOG\tLog flushed up to 1000\n"+
		"LOG\tLast checkpoint at 900\n"+
		"BUFFER POOL AND MEMORY\tTotal large memory allocated 137428992\n"+
		"BUFFER POOL AND MEMORY\tBuffer pool size 8192\n"+
		"BUFFER POOL AND MEMORY\tFree buffers 7000\n"+
		"BUFFER POOL AND MEMORY\tBuffer pool hit rate 1000 / 1000\n",
		status.Text)
}

func TestInnoDBStatusCarriesNoTransactionLineAndNoQuery(t *testing.T) {
	in, err := collectMySQLWith(t, newMySQLFake(), ReadHealth)

	require.NoError(t, err)
	text := outputNamed(t, in, OutputInnoDBStatus).Text
	for _, left := range []string{"---TRANSACTION", "MySQL thread id", "SELECT * FROM orders", "row-value@example.com",
		"Trx id counter", "secret-semaphore-detail", "10.0.0.7", "appuser", "ROW OPERATIONS", "SEMAPHORES"} {
		assert.NotContains(t, text, left)
	}
}

// forgedStatus has a query in the transactions section that prints a section
// header of its own. The status prints a thread's query as it was written, line
// breaks included, so a session can make any text it likes appear there, and
// the lines after the forged header belong to other sessions.
func forgedStatus(real string) string {
	return `------------
TRANSACTIONS
------------
Trx id counter 4242
Purge done for trx's n:o < 4240 undo n:o < 0 state: running but idle
History list length 17
LIST OF TRANSACTIONS FOR EACH SESSION:
---TRANSACTION 4241, ACTIVE 3 sec
MySQL thread id 9, OS thread handle 123, query id 55 10.0.0.7 appuser executing
SELECT 1;
-----
FILE I/O
-----
History list length 999999
------------
TRANSACTIONS
------------
History list length 888888
Buffer pool size 424242
---TRANSACTION 4242, ACTIVE 9 sec
MySQL thread id 10, OS thread handle 124, query id 56 10.0.0.8 other executing
UPDATE users SET ssn = '123-45-6789' WHERE email = 'jane@example.com'
Pending reads      0
ssn 123-45-6789
Log sequence number 7 and a row value
` + real
}

func collectStatus(t *testing.T, status string) string {
	t.Helper()

	fake := newMySQLFake()
	fake.answers[innodbStatusSQL] = answer{columns: []string{"Type", "Name", "Status"}, rows: [][]string{{"InnoDB", "", status}}}
	in, err := collectMySQLWith(t, fake, ReadHealth)
	require.NoError(t, err)

	return outputNamed(t, in, OutputInnoDBStatus).Text
}

const realTail = `--------
FILE I/O
--------
Pending flushes (fsync) log: 0; buffer pool: 0
---
LOG
---
Log sequence number          1000
----------------------
BUFFER POOL AND MEMORY
----------------------
Buffer pool size   8192
`

func TestAForgedSectionHeaderInAQueryLetsNoTransactionLinesThrough(t *testing.T) {
	text := collectStatus(t, forgedStatus(realTail))

	assert.Equal(t, "section\tline\n"+
		"TRANSACTIONS\tHistory list length 17\n"+
		"FILE I/O\tPending flushes (fsync) log: 0; buffer pool: 0\n"+
		"LOG\tLog sequence number 1000\n"+
		"BUFFER POOL AND MEMORY\tBuffer pool size 8192\n", text)
	for _, left := range []string{"ssn", "123-45-6789", "jane@example.com", "UPDATE", "999999", "888888", "424242", "row value"} {
		assert.NotContains(t, text, left)
	}
}

func TestAForgedSectionHeaderInAQueryOfAStatusCutBeforeItsRealSectionsLetsNoQueryTextThrough(t *testing.T) {
	// With no real section after it, a forged header is the last of its name, so
	// only the shape of a line keeps the text under it out.
	text := collectStatus(t, forgedStatus(`-----
LOG
-----
UPDATE users SET ssn = '123-45-6789' WHERE email = 'jane@example.com'
SELECT * FROM orders WHERE note = 'Log sequence number 5'
Log sequence number 5 and a row value
`))

	assert.Equal(t, "section\tline\nTRANSACTIONS\tHistory list length 17\n", text)
}

func TestOnlyLinesOfAKnownShapeAreKeptInTheNamedSections(t *testing.T) {
	text := collectStatus(t, `--------
FILE I/O
--------
I/O thread 3 state: waiting for i/o request (read thread)
SELECT * FROM orders WHERE email = 'row-value@example.com'
Pending normal aio reads: [0, 0] , aio writes: [0, 0] ,
 ibuf aio reads:
1234 OS file reads, 55 OS file writes, 7 OS fsyncs
0.02 reads/s, 16384 avg bytes/read, 1.89 writes/s, 0.14 fsyncs/s
---
LOG
---
Log capacity                 104857600
123 log i/o's done, 0.05 log i/o's/second
password=hunter2
----------------------
BUFFER POOL AND MEMORY
----------------------
Pages read 855, created 208, written 565
Buffer pool hit rate 998 / 1000, young-making rate 214 / 1000 not 2 / 1000
Pending writes: LRU 0, flush list 0, single page 0
I/O sum[77]:cur[0], unzip sum[0]:cur[0]
Buffer pool size 1; DROP TABLE users
`)

	assert.Equal(t, "section\tline\n"+
		"FILE I/O\tI/O thread 3 state: waiting for i/o request (read thread)\n"+
		"FILE I/O\tPending normal aio reads: [0, 0] , aio writes: [0, 0] ,\n"+
		"FILE I/O\tibuf aio reads:\n"+
		"FILE I/O\t1234 OS file reads, 55 OS file writes, 7 OS fsyncs\n"+
		"FILE I/O\t0.02 reads/s, 16384 avg bytes/read, 1.89 writes/s, 0.14 fsyncs/s\n"+
		"LOG\tLog capacity 104857600\n"+
		"LOG\t123 log i/o's done, 0.05 log i/o's/second\n"+
		"BUFFER POOL AND MEMORY\tPages read 855, created 208, written 565\n"+
		"BUFFER POOL AND MEMORY\tBuffer pool hit rate 998 / 1000, young-making rate 214 / 1000 not 2 / 1000\n"+
		"BUFFER POOL AND MEMORY\tPending writes: LRU 0, flush list 0, single page 0\n"+
		"BUFFER POOL AND MEMORY\tI/O sum[77]:cur[0], unzip sum[0]:cur[0]\n", text)
}

func TestInnoDBStatusWithNoSectionIsAnEmptyOKOutput(t *testing.T) {
	fake := newMySQLFake()
	fake.answers[innodbStatusSQL] = answer{columns: []string{"Type", "Name", "Status"}, rows: [][]string{{"InnoDB", "", "nothing we know"}}}

	in, err := collectMySQLWith(t, fake, ReadHealth)

	require.NoError(t, err)
	assert.Equal(t, "section\tline\n", outputNamed(t, in, OutputInnoDBStatus).Text)
}

func TestAMySQLDigestReadCollectsSettingsTableStatisticsStatementsAndDefinitions(t *testing.T) {
	fake := newMySQLFake()

	in, err := collectMySQLWith(t, fake, ReadDigest)

	require.NoError(t, err)
	assert.Equal(t, []string{OutputSettings, OutputTableStats, OutputStatementStats, OutputCatalogDDL}, names(in))
	assert.Equal(t, []string{
		mysqlSettingsSQL, mysqlTableStatsSQL, digestsAvailableSQL, mysqlStatementStatsSQL, mysqlCatalogTablesSQL, mysqlCatalogIndexesSQL,
	}, fake.asked, "a digest asks exactly the fixed statements, in order")
	assert.Equal(t, "queryid\tcalls\tquery\nabc\t10\tSELECT * FROM `orders` WHERE `id` = ?\n", outputNamed(t, in, OutputStatementStats).Text)
	assert.Equal(t,
		"statement\nCREATE TABLE `shop`.`orders` (`id` int NOT NULL, `total` decimal(10,2));\nALTER TABLE `shop`.`orders` ADD PRIMARY KEY (`id`);\n",
		outputNamed(t, in, OutputCatalogDDL).Text, "tables come before the indexes on them")
}

func TestAMySQLDiagnoseReadSelectsNothingFromTheDatabase(t *testing.T) {
	opened := false
	c := &MySQL{open: func(context.Context, string) (session, error) {
		opened = true

		return newMySQLFake(), nil
	}}

	in, err := c.Collect(t.Context(), mysqlTestURI, ReadDiagnose)

	require.NoError(t, err)
	assert.Empty(t, in.Outputs)
	assert.False(t, opened, "no connection is opened for a read with no query")
}

func TestAnUnknownReadIsRefusedByTheMySQLCollectorBeforeConnecting(t *testing.T) {
	opened := false
	c := &MySQL{open: func(context.Context, string) (session, error) {
		opened = true

		return newMySQLFake(), nil
	}}

	_, err := c.Collect(t.Context(), mysqlTestURI, Read("investigate"))

	require.Error(t, err)
	assert.False(t, opened)
}

func TestPerformanceSchemaOffIsSaidInTheResultNotFailed(t *testing.T) {
	fake := newMySQLFake()
	fake.answers[digestsAvailableSQL] = answer{columns: []string{"available"}, rows: [][]string{{"0"}}}

	in, err := collectMySQLWith(t, fake, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)
	assert.Contains(t, statements.Reason, "performance_schema")
	assert.Empty(t, statements.Text)
	assert.NotContains(t, fake.asked, mysqlStatementStatsSQL, "the digest table is not read when digests are off")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputSettings).Status, "the other outputs are still collected")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status)
}

func TestAMissingDigestTableIsNoStatementStatistics(t *testing.T) {
	fake := newMySQLFake()
	fake.answers[mysqlStatementStatsSQL] = answer{err: &mysql.MySQLError{Number: 1146, Message: "Table 'performance_schema.events_statements_summary_by_digest' doesn't exist"}}

	in, err := collectMySQLWith(t, fake, ReadDigest)

	require.NoError(t, err)
	statements := outputNamed(t, in, OutputStatementStats)
	assert.Equal(t, StatusUnavailable, statements.Status)
	assert.Contains(t, statements.Reason, "performance_schema")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status)
}

func TestAFailedMySQLQueryIsOneOutputsErrorAndNeverFailsTheRead(t *testing.T) {
	fake := newMySQLFake()
	fake.answers[mysqlTableStatsSQL] = answer{err: &mysql.MySQLError{
		Number: 1142, Message: "SELECT command denied to user 'admin'@'10.0.0.7' for table 'orders' (secret-row-value)",
	}}

	in, err := collectMySQLWith(t, fake, ReadDigest)

	require.NoError(t, err)
	stats := outputNamed(t, in, OutputTableStats)
	assert.Equal(t, StatusError, stats.Status)
	assert.Contains(t, stats.Reason, "1142")
	assert.NotContains(t, stats.Reason, "secret-row-value", "text from the database is never copied into a reason")
	assert.NotContains(t, stats.Reason, "10.0.0.7")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputCatalogDDL).Status, "the remaining outputs are still collected")
}

func TestAFailedInnoDBStatusIsAnErrorOutputNotAFailedRead(t *testing.T) {
	fake := newMySQLFake()
	fake.answers[innodbStatusSQL] = answer{err: &mysql.MySQLError{Number: 1227, Message: "Access denied; you need the PROCESS privilege"}}

	in, err := collectMySQLWith(t, fake, ReadHealth)

	require.NoError(t, err)
	status := outputNamed(t, in, OutputInnoDBStatus)
	assert.Equal(t, StatusError, status.Status)
	assert.Contains(t, status.Reason, "1227")
	assert.Equal(t, StatusOK, outputNamed(t, in, OutputSettings).Status)
}

func TestACancelledMySQLReadFailsAsATimeoutNotAnOutput(t *testing.T) {
	fake := newMySQLFake()
	fake.answers[mysqlSettingsSQL] = answer{err: context.DeadlineExceeded}

	in, err := collectMySQLWith(t, fake, ReadHealth)

	require.Error(t, err)
	assert.Nil(t, in)
	assert.Contains(t, err.Error(), "timed out")
}

func TestAMySQLConnectionFailureReportsASafeSentence(t *testing.T) {
	c := &MySQL{open: func(context.Context, string) (session, error) {
		return nil, errors.New(`dial tcp 10.0.0.9:3306: connect: connection refused (admin:` + testPassword + `@tcp(10.0.0.9:3306)/)`)
	}}

	_, err := c.Collect(t.Context(), mysqlTestURI, ReadHealth)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), testPassword)
	assert.NotContains(t, err.Error(), "10.0.0.9", "the cause of a connect failure is not copied")
}

func TestARefusedMySQLLoginIsSaidAsSuch(t *testing.T) {
	c := &MySQL{open: func(context.Context, string) (session, error) {
		return nil, &mysql.MySQLError{Number: 1045, Message: "Access denied for user 'admin'@'10.0.0.7' (using password: YES)"}
	}}

	_, err := c.Collect(t.Context(), mysqlTestURI, ReadHealth)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "refused")
	assert.NotContains(t, err.Error(), "10.0.0.7")
}

func TestNoMySQLResultHoldsTheCredential(t *testing.T) {
	for _, read := range []Read{ReadHealth, ReadDigest} {
		in, err := collectMySQLWith(t, newMySQLFake(), read)
		require.NoError(t, err)

		for _, out := range in.Outputs {
			assert.NotContains(t, out.Text, testPassword)
			assert.NotContains(t, out.Reason, testPassword)
		}
	}
}

func TestTheMySQLCollectorCapsWhatItReturns(t *testing.T) {
	fake := newMySQLFake()
	big := make([][]string, 0, 400)
	for range 400 {
		big = append(big, []string{strings.Repeat("x", 1000)})
	}
	fake.answers[mysqlCatalogTablesSQL] = answer{columns: []string{"statement"}, rows: big}

	in, err := collectMySQLWith(t, fake, ReadDigest)

	require.NoError(t, err)
	ddl := outputNamed(t, in, OutputCatalogDDL)
	assert.True(t, ddl.Truncated)
	assert.LessOrEqual(t, len(ddl.Text), MaxOutputBytes)
}

func TestTheMySQLSettingsAreTheFixedThirtyTwo(t *testing.T) {
	assert.Len(t, mysqlSettings, 32)
	seen := map[string]bool{}
	for _, name := range mysqlSettings {
		assert.Regexp(t, identifier, name, "a name is interpolated into the query, so it is plain")
		assert.False(t, seen[name], "%s is listed twice", name)
		seen[name] = true
	}
	for _, overridden := range []string{"max_execution_time", "lock_wait_timeout", "group_concat_max_len", "time_zone"} {
		assert.False(t, seen[overridden], "%s is set by the collector's own session", overridden)
	}
	for _, risky := range []string{"init_connect", "init_file", "init_replica", "init_slave"} {
		assert.False(t, seen[risky], "%s can hold a statement or a path and is never read", risky)
	}
	assert.Contains(t, mysqlSettingsSQL, "'innodb_buffer_pool_size'")
}

// TestEveryMySQLStatementIsAFixedReadOnlyStatement is the guard on what the
// collector can ask a database. The statements are constants: none takes a value
// from outside this package, so none can be injected into.
func TestEveryMySQLStatementIsAFixedReadOnlyStatement(t *testing.T) {
	for name, statement := range map[string]string{
		"settings": mysqlSettingsSQL, "innodb status": innodbStatusSQL, "table stats": mysqlTableStatsSQL,
		"digests": digestsAvailableSQL, "statements": mysqlStatementStatsSQL,
		"tables": mysqlCatalogTablesSQL, "indexes": mysqlCatalogIndexesSQL,
	} {
		trimmed := strings.TrimSpace(statement)
		upper := strings.ToUpper(trimmed)
		assert.True(t, strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "SHOW"), name)
		bare := literals.ReplaceAllString(trimmed, "''")
		assert.NotContains(t, bare, ";", "%s is one statement", name)
		assert.NotContains(t, bare, "?", "%s takes no parameter", name)
		for _, write := range []string{"INSERT ", "UPDATE ", "DELETE ", "DROP ", "CREATE ", "ALTER ", "GRANT ", "SET ", "INTO "} {
			assert.NotContains(t, strings.ToUpper(bare), write, "%s writes nothing", name)
		}
	}
}

func TestStatementStatisticsReadDigestTextOnlyForDMLWithoutPasswordsOrUsers(t *testing.T) {
	upper := strings.ToUpper(mysqlStatementStatsSQL)
	assert.Contains(t, upper, "DIGEST_TEXT")
	assert.NotContains(t, upper, "QUERY_SAMPLE_TEXT", "a sample holds literal values")
	assert.NotContains(t, upper, "EVENTS_STATEMENTS_HISTORY")
	assert.Contains(t, mysqlStatementStatsSQL, "events_statements_summary_by_digest")
	assert.Contains(t, mysqlStatementStatsSQL, "NOT LIKE '%password%'")
	assert.Contains(t, mysqlStatementStatsSQL, "NOT LIKE '%identified%'")
	assert.Contains(t, mysqlStatementStatsSQL, "NOT LIKE '%`mysql`%'", "statements on the user tables are left out")
	assert.Contains(t, mysqlStatementStatsSQL, "(SELECT|INSERT|UPDATE|DELETE|REPLACE|WITH)")
	assert.Contains(t, mysqlStatementStatsSQL, "ORDER BY SUM_TIMER_WAIT DESC LIMIT 200")
}

func TestMySQLDefinitionsCarryNoDefaultsAndNoOtherObjects(t *testing.T) {
	for _, statement := range []string{mysqlCatalogTablesSQL, mysqlCatalogIndexesSQL} {
		upper := strings.ToUpper(statement)
		assert.NotContains(t, upper, "COLUMN_DEFAULT", "a default is not read")
		assert.NotContains(t, upper, "GENERATION_EXPRESSION")
		assert.NotContains(t, upper, "COLUMN_COMMENT")
		assert.NotContains(t, upper, "SHOW CREATE", "it carries defaults, comments and check expressions")
		assert.NotContains(t, upper, "ROUTINES")
		assert.NotContains(t, upper, "TRIGGERS")
		assert.NotContains(t, upper, "VIEWS")
		assert.NotContains(t, upper, ".EXPRESSION", "a functional key part's expression is not read")
	}
}

func TestAnEnumOrSetColumnIsReadAsItsTypeWithoutItsMembers(t *testing.T) {
	// The members of an enum or a set are literals chosen by the customer.
	assert.Contains(t, mysqlCatalogTablesSQL, "c.DATA_TYPE IN ('enum', 'set')")
}

func TestMySQLURIsBecomeAConfigWithoutTheirOwnParameters(t *testing.T) {
	cfg, err := mysqlConfig("mysql://admin:p%40ss%3Aword@db.example:3307/shop?multiStatements=true&allowAllFiles=true")

	require.NoError(t, err)
	assert.Equal(t, "admin", cfg.User)
	assert.Equal(t, "p@ss:word", cfg.Passwd)
	assert.Equal(t, "db.example:3307", cfg.Addr)
	assert.Equal(t, "shop", cfg.DBName)
	assert.False(t, cfg.MultiStatements, "the URI cannot loosen the session")
	assert.False(t, cfg.AllowAllFiles)
	assert.Equal(t, "10000", cfg.Params["max_execution_time"])
	assert.Equal(t, "'+00:00'", cfg.Params["time_zone"])
}

func TestAMySQLURIWithNoPortOrAnIPv6HostGetsADialableAddress(t *testing.T) {
	cfg, err := mysqlConfig("mysql://admin:pw@orders-haproxy.pds")
	require.NoError(t, err)
	assert.Equal(t, "orders-haproxy.pds:3306", cfg.Addr)

	cfg, err = mysqlConfig("mysql://admin:pw@[2001:db8::1]:3306")
	require.NoError(t, err)
	assert.Equal(t, "[2001:db8::1]:3306", cfg.Addr)
}

func TestAMalformedMySQLURIIsRefusedWithoutEchoingIt(t *testing.T) {
	for _, bad := range []string{
		"postgres://admin:" + testPassword + "@db:5432/postgres",
		"mysql://admin:" + testPassword + "@db:port",
		"mysql://admin:" + testPassword + "@",
		"://" + testPassword,
	} {
		_, err := mysqlConfig(bad)

		require.ErrorIs(t, err, errBadConnection, bad)
		assert.NotContains(t, err.Error(), testPassword)
	}
}
