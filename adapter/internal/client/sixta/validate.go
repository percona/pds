package sixta

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The most of each field a result keeps. What Sixta says is stored and shown to
// customers, so none of it is trusted to be small, or to be what it claims.
const (
	maxReportBytes    = 64 << 10
	maxIDRunes        = 200
	maxTitleRunes     = 200
	maxSeverityRunes  = 32
	maxDetailRunes    = 4000
	maxObjectRunes    = 500
	maxIndexSQLRunes  = 2000
	maxTalkToSixtaURL = 2048
)

// indexStatement is how a statement opens: CREATE INDEX, CREATE UNIQUE INDEX or
// DROP INDEX, then something.
var indexStatement = regexp.MustCompile(`(?i)^(?:create (?:unique )?index|drop index) \S`)

// sanitise cuts every field to its limit and drops what is not what it must be:
// a finding's statement unless it is one index statement, and the link to Sixta
// unless it is an https address. A field that is dropped leaves the rest of the
// result as it was.
func (r *Result) sanitise() {
	r.Report = clipBytes(r.Report, maxReportBytes)
	for i := range r.Findings {
		f := &r.Findings[i]
		f.ID = clipRunes(f.ID, maxIDRunes)
		f.Title = clipRunes(f.Title, maxTitleRunes)
		f.Severity = clipRunes(f.Severity, maxSeverityRunes)
		f.Detail = clipRunes(f.Detail, maxDetailRunes)
		f.Recommendation = clipRunes(f.Recommendation, maxDetailRunes)
		f.Object = clipRunes(f.Object, maxObjectRunes)
		f.SQL = indexStatementOnly(f.SQL)
	}
	if r.Allowance != nil {
		r.Allowance.TalkToSixtaURL = httpsLinkOnly(r.Allowance.TalkToSixtaURL)
	}
}

// indexStatementOnly returns the statement when it is exactly one CREATE INDEX
// or DROP INDEX that is safe to copy into a SQL client, and an empty string
// otherwise. It is on one line, so it cannot hide a second one, holds no
// backslash, which starts a client's own commands such as psql's \!, and holds no
// comment, control, bidirectional or invisible character, which can make it read
// as something other than what it does. A single semicolon may end it.
func indexStatementOnly(statement string) string {
	statement = strings.TrimSpace(statement)
	if utf8.RuneCountInString(statement) > maxIndexSQLRunes || !indexStatement.MatchString(statement) {
		return ""
	}
	if strings.Contains(statement, "--") || strings.Contains(statement, "/*") || strings.Contains(statement, "*/") {
		return ""
	}
	body := strings.TrimSuffix(statement, ";")
	if strings.ContainsAny(body, ";\\") || !plainText(statement) {
		return ""
	}

	return statement
}

// httpsLinkOnly returns the link when it is an https address with a host and no
// credentials, and an empty string otherwise.
func httpsLinkOnly(link string) string {
	if link == "" || len(link) > maxTalkToSixtaURL || !plainText(link) || strings.ContainsRune(link, ' ') {
		return ""
	}
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}

	return link
}

// plainText says whether text is valid UTF-8 made of visible characters and
// plain spaces: no control character, no format character such as a
// bidirectional override or a zero width one, and no other kind of space,
// which includes the line and paragraph separators.
func plainText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		switch {
		case r == ' ':
		case r == utf8.RuneError, unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.IsSpace(r):
			return false
		}
	}

	return true
}

// clipRunes cuts text to n characters, on a character boundary.
func clipRunes(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}

	return string([]rune(text)[:n])
}

// clipBytes cuts text to n bytes, on a character boundary.
func clipBytes(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}

	return text[:n]
}
