package sixtainputs

import "strings"

// stripSQLComments removes the comments from a statement's text and reports
// whether it could. pg_stat_statements keeps the statement as it was written
// with its constants replaced, but a comment is not a constant, so what an
// application put in one (a user id, a request path) would ride along. A comment
// becomes one space. Text the scanner cannot follow to its end, such as an
// unterminated quote or comment, is not returned at all: nothing is guessed
// about where a comment ends.
func stripSQLComments(text string) (string, bool) {
	if !strings.Contains(text, "/*") && !strings.Contains(text, "--") {
		return text, true
	}

	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '/' && strings.HasPrefix(text[i:], "/*"):
			end, ok := blockCommentEnd(text, i)
			if !ok {
				return "", false
			}
			out.WriteByte(' ')
			i = end
		case c == '-' && strings.HasPrefix(text[i:], "--"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				end = len(text) - i
			}
			out.WriteByte(' ')
			i += end
		case c == '\'':
			end, ok := quotedEnd(text, i, '\'', escapeString(text, i))
			if !ok {
				return "", false
			}
			out.WriteString(text[i:end])
			i = end
		case c == '"':
			end, ok := quotedEnd(text, i, '"', false)
			if !ok {
				return "", false
			}
			out.WriteString(text[i:end])
			i = end
		case c == '$':
			end, ok := dollarQuotedEnd(text, i)
			if !ok {
				return "", false
			}
			out.WriteString(text[i:end])
			i = end
		default:
			out.WriteByte(c)
			i++
		}
	}

	return out.String(), true
}

// blockCommentEnd returns the index after the block comment that starts at i.
// PostgreSQL block comments nest.
func blockCommentEnd(text string, i int) (int, bool) {
	depth := 0
	for i < len(text) {
		switch {
		case strings.HasPrefix(text[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(text[i:], "*/"):
			depth--
			i += 2
			if depth == 0 {
				return i, true
			}
		default:
			i++
		}
	}

	return 0, false
}

// escapeString says whether the quote at i opens an E'...' string, where a
// backslash escapes the next character.
func escapeString(text string, i int) bool {
	if i == 0 || (text[i-1] != 'e' && text[i-1] != 'E') {
		return false
	}

	return i == 1 || !isIdentifierByte(text[i-2])
}

// quotedEnd returns the index after the quoted string or identifier that opens
// at i. A doubled quote is a quote inside it.
func quotedEnd(text string, i int, quote byte, backslash bool) (int, bool) {
	for j := i + 1; j < len(text); j++ {
		switch {
		case backslash && text[j] == '\\':
			j++
		case text[j] == quote:
			if j+1 < len(text) && text[j+1] == quote {
				j++

				continue
			}

			return j + 1, true
		}
	}

	return 0, false
}

// dollarQuotedEnd returns the index after what a dollar sign at i starts: past
// the whole $tag$ ... $tag$ string, or past the dollar sign alone when it begins
// a placeholder such as $1 or sits inside a name.
func dollarQuotedEnd(text string, i int) (int, bool) {
	// A dollar sign inside an identifier, as in a$b$, is part of its name.
	if i > 0 && isIdentifierByte(text[i-1]) {
		return i + 1, true
	}
	j := i + 1
	if j < len(text) && text[j] >= '0' && text[j] <= '9' {
		return j, true
	}
	for j < len(text) && isIdentifierByte(text[j]) {
		j++
	}
	if j >= len(text) || text[j] != '$' {
		return i + 1, true
	}
	tag := text[i : j+1]
	end := strings.Index(text[j+1:], tag)
	if end < 0 {
		return 0, false
	}

	return j + 1 + end + len(tag), true
}

func isIdentifierByte(c byte) bool {
	return c == '_' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
