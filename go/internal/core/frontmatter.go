package core

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Front matter is parsed with a deliberately small hand-written reader, not a
// YAML library: the whole tool depends on stdlib only, and a note's header is a
// flat key/value block by contract (SPEC.md). Anything a real YAML parser would
// add here — anchors, block scalars, nested maps — is something the format does
// not allow in the first place.
//
// Locked by tests/vectors/frontmatter.json, the same file the Python
// implementation reads.

// frontMatterLines removes a leading UTF-8 BOM, checks that the opening line
// is exactly `---`, and returns the header lines plus the body after the
// closing `---` line. The closing delimiter must be a whole line with only
// optional trailing spaces/CR; a line such as `---not` is ordinary content.
func frontMatterLines(text string) ([]string, string, bool) {
	text = strings.TrimPrefix(text, "\ufeff")
	firstNL := strings.IndexByte(text, '\n')
	if firstNL < 0 || !isFrontMatterDelimiter(text[:firstNL]) {
		return nil, text, false
	}
	rest := text[firstNL+1:]
	var lines []string
	start := 0
	for {
		nl := strings.IndexByte(rest[start:], '\n')
		line := rest[start:]
		next := len(rest)
		if nl >= 0 {
			line = rest[start : start+nl]
			next = start + nl + 1
		}
		if isFrontMatterDelimiter(line) {
			return lines, rest[next:], true
		}
		lines = append(lines, line)
		if nl < 0 {
			return nil, text, false
		}
		start = next
	}
}

func isFrontMatterDelimiter(line string) bool {
	return strings.TrimRight(line, " \t\r") == "---"
}

// ParseFrontMatter returns the note's header fields, or an empty map when the
// text has no front matter or the block is never closed.
//
// Values are flattened to strings on purpose: a list `[a, b]` becomes "a, b",
// which SplitList then splits back. Items that contain a comma, `#`, leading
// or trailing space, or a quote keep double-quoted (escaped) form so the
// timeline survives the flattening losslessly. Both parsers (this one and the
// manifest reader) therefore feed SplitList a shape it understands.
func ParseFrontMatter(text string) map[string]string {
	fields := map[string]string{}
	lines, _, ok := frontMatterLines(text)
	if !ok {
		return fields
	}
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if !strings.Contains(line, ":") {
			continue
		}
		// A line starting with space, tab or dash is a nested value or a list
		// item — the flat contract says it belongs to no key here, so it is
		// skipped rather than guessed at.
		if line[0] == ' ' || line[0] == '\t' || line[0] == '-' {
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		fields[strings.TrimSpace(key)] = parseFrontMatterValue(value)
	}
	return fields
}

// parseFrontMatterValue trims a scalar, strips an unquoted line-end comment
// (` # ...`), unwraps quotes without touching their contents, and flattens a
// bracketed list to "a, b".
func parseFrontMatterValue(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if inner, ok := unquoteFrontMatterValue(s); ok {
		return inner
	}
	if s[0] == '[' {
		if end := listEnd(s); end > 0 {
			parts := splitListItems(s[1:end])
			for i := range parts {
				parts[i] = formatFrontMatterListItem(parseFrontMatterListItem(parts[i]))
			}
			return strings.Join(parts, ", ")
		}
	}
	return strings.TrimSpace(stripInlineComment(s))
}

// listEnd finds the closing `]` outside quotes, stopping at a line-end
// comment so `[a, b] # yorum` still parses as a list. A quote only opens at
// the start of an item, so the apostrophe in `don't` is ordinary data.
func listEnd(s string) int {
	var quote byte
	atItemStart := true
	for i := 1; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '\'' && c == '\'' && i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			if atItemStart {
				quote = c
			}
		case c == ',':
			atItemStart = true
		case c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '	'):
			return -1
		case c == ']':
			return i
		case c != ' ' && c != '	':
			atItemStart = false
		}
	}
	return -1
}

func splitListItems(s string) []string {
	var parts []string
	start := 0
	var quote byte
	atItemStart := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '\'' && c == '\'' && i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			if atItemStart {
				quote = c
			}
		case ',':
			parts = append(parts, s[start:i])
			start = i + 1
			atItemStart = true
			continue
		default:
			if c != ' ' && c != '	' {
				atItemStart = false
			}
			continue
		}
	}
	return append(parts, s[start:])
}

// scanQuoted reads a quoted scalar starting at s[0]. Double quotes honour
// YAML backslash escapes (`\"`, `\\`, `\/`, `\n`, `	`, `\r`, `\uXXXX` incl.
// surrogate pairs and `\UXXXXXXXX`); single quotes honour YAML's doubled `”`.
// It returns the unescaped value, the index just past the closing quote and
// whether the closing quote was found.
func scanQuoted(s string) (string, int, bool) {
	quote := s[0]
	var raw strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if quote == '\'' && c == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				raw.WriteString("''")
				i++
				continue
			}
			return strings.ReplaceAll(raw.String(), "''", "'"), i + 1, true
		}
		if quote == '"' && c == '\\' && i+1 < len(s) {
			// Keep the escape intact for the decoding pass; skipping the next
			// byte keeps it from being mistaken for a closing quote.
			raw.WriteByte('\\')
			raw.WriteByte(s[i+1])
			i++
			continue
		}
		if c == quote {
			value := raw.String()
			if quote == '"' {
				value = unescapeDoubleQuoted(value)
			}
			return value, i + 1, true
		}
		raw.WriteByte(c)
	}
	value := raw.String()
	if quote == '"' {
		value = unescapeDoubleQuoted(value)
	} else {
		value = strings.ReplaceAll(value, "''", "'")
	}
	return value, len(s), false
}

// unescapeDoubleQuoted resolves the escape sequences YAML defines for a
// double-quoted scalar. An unknown or malformed escape is kept verbatim rather
// than silently dropping the backslash (which would turn "\q" into "q"); known
// escapes around it are still resolved.
func unescapeDoubleQuoted(raw string) string {
	if !strings.Contains(raw, `\`) {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		if raw[i] != '\\' {
			b.WriteByte(raw[i])
			i++
			continue
		}
		if i+1 >= len(raw) {
			b.WriteByte('\\')
			break
		}
		esc := raw[i+1]
		switch esc {
		case '"':
			b.WriteByte('"')
			i += 2
		case '\\':
			b.WriteByte('\\')
			i += 2
		case '/':
			b.WriteByte('/')
			i += 2
		case 'n':
			b.WriteByte('\n')
			i += 2
		case 't':
			b.WriteByte('	')
			i += 2
		case 'r':
			b.WriteByte('\r')
			i += 2
		case 'u', 'U':
			digits := 4
			if esc == 'U' {
				digits = 8
			}
			r, ok := hexRune(raw[i+2:], digits)
			if !ok {
				b.WriteString(raw[i : i+2])
				i += 2
				continue
			}
			if esc == 'u' && utf16.IsSurrogate(r) {
				// A high surrogate may pair with a following \uXXXX low one.
				if r >= 0xD800 && r <= 0xDBFF && i+12 <= len(raw) &&
					raw[i+6] == '\\' && raw[i+7] == 'u' {
					if low, ok := hexRune(raw[i+8:], 4); ok && low >= 0xDC00 && low <= 0xDFFF {
						b.WriteRune(utf16.DecodeRune(r, low))
						i += 12
						continue
					}
				}
				b.WriteString(raw[i : i+6])
				i += 6
				continue
			}
			if !utf8.ValidRune(r) {
				b.WriteString(raw[i : i+2+digits])
				i += 2 + digits
				continue
			}
			b.WriteRune(r)
			i += 2 + digits
		default:
			// Unknown escape: preserve the backslash and its letter.
			b.WriteByte('\\')
			b.WriteByte(esc)
			i += 2
		}
	}
	return b.String()
}

// hexRune reads n hex digits from s as a rune.
func hexRune(s string, n int) (rune, bool) {
	if len(s) < n {
		return 0, false
	}
	var r rune
	for i := 0; i < n; i++ {
		c := s[i]
		var d rune
		switch {
		case c >= '0' && c <= '9':
			d = rune(c - '0')
		case c >= 'a' && c <= 'f':
			d = rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = rune(c-'A') + 10
		default:
			return 0, false
		}
		r = r*16 + d
	}
	return r, true
}

// unquoteFrontMatterValue unwraps a quoted scalar. Anything after the closing
// quote (such as a trailing comment) is ignored, while `#` inside the quotes
// is kept verbatim.
func unquoteFrontMatterValue(s string) (string, bool) {
	if s == "" || (s[0] != '"' && s[0] != '\'') {
		return "", false
	}
	if value, _, closed := scanQuoted(s); closed {
		return value, true
	}
	return strings.Trim(s, string(s[0])), true
}

// stripInlineComment removes a YAML line-end comment: a `#` at the start of
// the value or preceded by a space/tab. A `#` inside a word is data.
func stripInlineComment(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return s
}

func parseFrontMatterListItem(raw string) string {
	s := strings.TrimSpace(raw)
	if inner, ok := unquoteFrontMatterValue(s); ok {
		return inner
	}
	return strings.TrimSpace(stripInlineComment(s))
}

// formatFrontMatterListItem keeps an item lossless inside the flattened list:
// a comma, `#`, edge whitespace or quote would otherwise change meaning when
// SplitList reads the joined string back.
func formatFrontMatterListItem(value string) string {
	if value == "" {
		return ""
	}
	needsQuote := strings.ContainsAny(value, ",#") ||
		value != strings.TrimSpace(value) ||
		strings.ContainsAny(value, `'"`)
	if !needsQuote {
		return value
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' || value[i] == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(value[i])
	}
	b.WriteByte('"')
	return b.String()
}

// SplitBody drops the front matter and returns the prose below it. Scoring runs
// on the body alone so that a header field never counts twice — once as its own
// weighted field and again as body text.
func SplitBody(text string) string {
	_, body, ok := frontMatterLines(text)
	if !ok {
		return body
	}
	return body
}
