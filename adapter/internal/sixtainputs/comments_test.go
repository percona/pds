package sixtainputs

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestCommentsAreStrippedFromStatementText(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"no comment":                 {"SELECT * FROM orders WHERE id = $1", "SELECT * FROM orders WHERE id = $1"},
		"a block comment":            {"/* user_id=42 */ SELECT * FROM orders WHERE id = $1", "SELECT * FROM orders WHERE id = $1"},
		"a trailing block":           {"SELECT 1 /*application:billing,route:/pay*/", "SELECT 1"},
		"a block mid statement":      {"SELECT a/* secret */,b FROM t", "SELECT a ,b FROM t"},
		"nested block comments":      {"SELECT 1 /* a /* b */ still comment */ FROM t", "SELECT 1 FROM t"},
		"a line comment":             {"SELECT 1 -- ceo@acme.com\nFROM t", "SELECT 1 FROM t"},
		"a line comment at end":      {"SELECT 1 FROM t -- ceo@acme.com", "SELECT 1 FROM t"},
		"two line comments":          {"-- one\nSELECT 1 -- two\n-- three\nFROM t", "SELECT 1 FROM t"},
		"an operator then a comment": {"SELECT a<--b\nFROM t", "SELECT a< FROM t"},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := stripSQLComments(tc.in)

			require.True(t, ok)
			assert.Equal(t, tc.want, oneLine(got))
		})
	}
}

func TestCommentMarkersInsideQuotesAreKept(t *testing.T) {
	for name, in := range map[string]string{
		"a quoted identifier":       `SELECT "a--b", "c/*d*/" FROM t`,
		"a quoted identifier quote": `SELECT "a""--b" FROM t`,
		"a string":                  `SELECT 'x -- y /* z */' FROM t`,
		"a string with a quote":     `SELECT 'it''s -- not a comment' FROM t`,
		"an escape string":          `SELECT E'\' -- still inside' FROM t`,
		"a dollar quoted string":    `SELECT $$ -- /* inside $$ FROM t`,
		"a tagged dollar quoted":    `SELECT $tag$ -- /* $$ inside $tag$ FROM t`,
		"a placeholder is no quote": `SELECT $1, $2 FROM t WHERE a = $10`,
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := stripSQLComments(in)

			require.True(t, ok)
			assert.Equal(t, in, got)
		})
	}
}

func TestACommentAfterAQuoteIsStillStripped(t *testing.T) {
	got, ok := stripSQLComments(`SELECT "a" /* secret */ , 'b' -- secret
FROM t /* secret */`)

	require.True(t, ok)
	assert.Equal(t, `SELECT "a" , 'b' FROM t`, oneLine(got))
	assert.NotContains(t, got, "secret")
}

func TestAStatementThatCannotBeScannedIsDropped(t *testing.T) {
	for name, in := range map[string]string{
		"an unterminated block comment": "SELECT 1 /* never ends",
		"an unterminated nested block":  "SELECT 1 /* a /* b */",
		"an unterminated string":        "SELECT 'oops -- ceo@acme.com",
		"an unterminated identifier":    `SELECT "oops /* ceo@acme.com`,
		"an unterminated dollar quote":  "SELECT $x$ oops -- ceo@acme.com",
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := stripSQLComments(in)

			assert.False(t, ok)
			assert.Empty(t, got)
		})
	}
}

func TestATextWithNoCommentMarkerIsReturnedAsItIs(t *testing.T) {
	got, ok := stripSQLComments("SELECT 'unterminated")

	require.True(t, ok, "nothing to strip means nothing to leak")
	assert.Equal(t, "SELECT 'unterminated", got)
}

func TestStatementStatisticsCarryNoCommentAndDropWhatCannotBeScanned(t *testing.T) {
	fake := newFake()
	fake.answers[statementStatsSQL] = answer{
		columns: []string{"queryid", "calls", "query"},
		rows: [][]string{
			{"1", "10", "SELECT * FROM orders /* user_id=42 */ WHERE id = $1 -- ceo@acme.com\nAND x = $2"},
			{"2", "20", "SELECT 1 /* never ends ceo@acme.com"},
			{"3", "30", "SELECT * FROM t WHERE a = $1"},
		},
	}

	in, err := collectWith(t, fake, ReadDigest)

	require.NoError(t, err)
	assert.Equal(t, "queryid\tcalls\tquery\n"+
		"1\t10\tSELECT * FROM orders WHERE id = $1 AND x = $2\n"+
		"3\t30\tSELECT * FROM t WHERE a = $1\n",
		outputNamed(t, in, OutputStatementStats).Text)
}
