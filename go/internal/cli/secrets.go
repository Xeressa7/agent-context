package cli

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Secret detection, shared by validation, the sync gate and the import. The
// shape SPEC recommends ("wants ADMIN_SECRET, the value lives outside") is
// legitimate: a name, a placeholder or a reference to a variable is no finding,
// only a value is.

type secretRule struct {
	name string
	re   *regexp.Regexp // group 1, when present, is the value
	ok   func(value string) bool
}

// assigned matches `NAME = value` in prose, YAML, JSON, shell and Markdown; the
// word may be the tail of a longer name (GITHUB_TOKEN, DB_PASSWORD).
func assigned(words string) *regexp.Regexp {
	const wrap = "[ \\t\"'`*]*"
	return regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])[\p{L}\p{N}_.-]*(?:` + words + `)` + wrap + `[:=]` + wrap +
		"([^\\s\"'`,;|)\\]}]+)")
}

var secretRules = []secretRule{
	{"ozel anahtar blogu", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----\s*\S`), nil},
	{"github anahtari", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), notRepeated},
	{"anthropic anahtari", regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_-]{16,})`), hasDigit},
	{"sk- anahtari", regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{20,})`), hasDigit},
	{"aws anahtari", regexp.MustCompile(`\b((?:AKIA|ASIA)[0-9A-Z]{16})\b`), notRepeated},
	{"jwt", regexp.MustCompile(`\b(eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`), notRepeated},
	{"bearer", regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9+/=_.~-]{20,})`), hasDigit},
	{"parolali adres", regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/:@]+:([^\s/@]{4,})@`), isPassword},
	{"atanmis parola", assigned(`password|passwd|pwd|parola|[şs][iıİ]fre`), isPassword},
	{"atanmis anahtar", assigned(`api[_-]?key|access[_-]?key|secret|token`), isKey},
}

type secretHit struct{ rule, value string }

// findSecrets reports every value found; callers show only the rule's name.
func findSecrets(text string) []secretHit {
	var out []secretHit
	seen := map[string]bool{}
	for _, r := range secretRules {
		for _, m := range r.re.FindAllStringSubmatch(text, -1) {
			value := m[0]
			if len(m) > 1 {
				value = m[1]
			}
			if (r.ok != nil && !r.ok(value)) || seen[value] {
				continue
			}
			seen[value] = true
			out = append(out, secretHit{r.name, value})
		}
	}
	return out
}

func hasDigit(v string) bool {
	return strings.ContainsAny(v, "0123456789") && notRepeated(v)
}

// notRepeated rejects "ghp_xxxxxxxx…".
func notRepeated(v string) bool {
	distinct := map[rune]bool{}
	for _, r := range v[len(v)*2/5:] {
		distinct[r] = true
	}
	return len(distinct) >= 5
}

var (
	secretPlaceholder = regexp.MustCompile(`(?i)\*{3}|x{4}|\.\.\.|…|^<|^\$|\$\{|\$\(|\{\{|^%\w+%|^\w[\w.]*\(|^your[_-]`)
	secretReference   = regexp.MustCompile(`(?i)^(?:os\.|process\.|env[.:]|settings\.|config\.|secrets?\.|self\.|https?://|[~./\\]|[a-z]:\\)`)
	identifier        = regexp.MustCompile(`^[\p{L}_.:/-]+$`)
	letterRun         = regexp.MustCompile(`^[A-Za-z]{16,}$`)
	dateOrNumber      = regexp.MustCompile(`^(?:\d{4}-\d\d-\d\d.*|\d{1,5}|\d+(?:[.,:]\d+)+)$`)
)

// isValue tells a stated value from a placeholder, a reference to a variable
// or a word of the sentence. A long unbroken run of letters may be a value.
func isValue(v string) bool {
	if secretPlaceholder.MatchString(v) || secretReference.MatchString(v) || dateOrNumber.MatchString(v) {
		return false
	}
	return !identifier.MatchString(v) || letterRun.MatchString(v)
}

func isPassword(v string) bool {
	v = strings.TrimRight(v, ".:=")
	return len([]rune(v)) >= 6 && isValue(v)
}

// isKey is stricter: "token: 200k" and "secret: v2" are ordinary notes.
func isKey(v string) bool {
	v = strings.TrimRight(v, ".:=")
	return len(v) >= 12 && isValue(v) && strings.IndexFunc(v, unicode.IsLetter) >= 0
}

// decodeText returns a file's text; UTF-16 (Windows exports) is converted.
// ok is false for binary content.
func decodeText(data []byte) (string, bool) {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order, data = binary.LittleEndian, data[2:]
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order, data = binary.BigEndian, data[2:]
	default:
		head := data[:min(len(data), 4096)]
		even, odd := 0, 0
		for i, b := range head {
			if b == 0 {
				if i%2 == 0 {
					even++
				} else {
					odd++
				}
			}
		}
		switch {
		case even+odd == 0:
			return string(data), true
		case odd > len(head)/4 && even < len(head)/50+1:
			order = binary.LittleEndian
		case even > len(head)/4 && odd < len(head)/50+1:
			order = binary.BigEndian
		default:
			return "", false
		}
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[2*i:])
	}
	return string(utf16.Decode(units)), true
}
