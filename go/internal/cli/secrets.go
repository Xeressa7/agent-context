package cli

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/Xeressa7/agent-context/go/internal/memsync"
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

// assigned matches `NAME = value` in prose, YAML, JSON, shell, Markdown and
// table cells; words may stand anywhere in the name (STRIPE_SECRET_KEY).
func assigned(words string) *regexp.Regexp {
	const wrap = "[ \\t\"'`*]*"
	return regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])[\p{L}\p{N}_.-]*(?:` + words + `)[\p{L}\p{N}_.-]*` + wrap + `[:=|]` + wrap +
		"([^\\s\"'`,;|)\\]}]+)")
}

var secretRules = []secretRule{
	{"ozel anahtar blogu", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----\s*\S`), nil},
	// Tokens recognisable by their own shape.
	{"erisim anahtari", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-ant-[A-Za-z0-9_-]{16,}|sk-[A-Za-z0-9_-]{20,}|` +
		`[sr]k_(?:live|test)_[A-Za-z0-9]{16,}|(?:AKIA|ASIA)[0-9A-Z]{16}|AIza[A-Za-z0-9_-]{30,}|xox[a-z]-[A-Za-z0-9-]{16,}|` +
		`glpat-[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{30,}|\d{8,10}:AA[A-Za-z0-9_-]{30,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`), hasDigit},
	{"yetki basligi", regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+([A-Za-z0-9+/=_.~-]{16,})`), looksRandom},
	{"parolali adres", regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/:@]+:([^\s/@]{4,})@`), isPassword},
	{"komutta parola", regexp.MustCompile(`(?i)\bcurl\b[^\n]*?\s(?:-u|--user)[ =]*["']?[^\s:"']+:([^\s"']{4,})`), isPassword},
	{"atanmis parola", assigned(`password|passwd|pwd|parola|[şs][iıİ]fre`), isPassword},
	{"atanmis anahtar", assigned(`secret|token|key`), isKey},
}

type secretHit = memsync.Finding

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
			out = append(out, secretHit{Rule: r.name, Value: value})
		}
	}
	return out
}

func hasDigit(v string) bool {
	return strings.ContainsAny(v, "0123456789") && varied(v)
}

// varied rejects "ghp_xxxxxxxx…".
func varied(v string) bool {
	distinct := map[rune]bool{}
	for _, r := range v[len(v)*2/5:] {
		distinct[r] = true
	}
	return len(distinct) >= 5
}

var (
	secretPlaceholder = regexp.MustCompile(`(?i)\*{3}|x{4}|\.\.\.|…|^<|^\$|\$\{|\$\(|\{\{|^%\w+%|^\w[\w.]*\(|^your[_-]|^1password$`)
	secretReference   = regexp.MustCompile(`(?i)^(?:os\.|process\.|env[.:]|settings\.|config\.|secrets?\.|self\.|https?://|[~./\\]|[a-z]:\\)`)
	identifier        = regexp.MustCompile(`^[\p{L}_.:/-]+$`)
	letterRun         = regexp.MustCompile(`^[A-Za-z]{16,}$`)
	dateOrNumber      = regexp.MustCompile(`^(?:\d{4}-\d\d-\d\d.*|\d{1,5}|\d+(?:[.,:]\d+)+)$`)
	longHex           = regexp.MustCompile(`^0x[0-9a-fA-F]{40,}$`)
)

// isPassword tells a stated password from a placeholder, a reference to a
// variable or a word of the sentence.
func isPassword(v string) bool {
	v = strings.TrimRight(v, ".:=")
	if secretPlaceholder.MatchString(v) || secretReference.MatchString(v) || dateOrNumber.MatchString(v) {
		return false
	}
	return len([]rune(v)) >= 6 && (!identifier.MatchString(v) || letterRun.MatchString(v))
}

// isKey is stricter, because "key" and "token" are everyday words: "token:
// 200k", "secret: prod/db-v2" and "design token: color-500" are ordinary notes.
func isKey(v string) bool {
	return longHex.MatchString(v) || (!secretPlaceholder.MatchString(v) && (letterRun.MatchString(v) || looksRandom(v)))
}

// looksRandom: a long run that mixes letters and digits, or both cases and
// digits across the whole value. Words joined by dashes do not qualify.
func looksRandom(v string) bool {
	mixed := func(s string) (upper, lower, digit bool) {
		for _, r := range s {
			upper = upper || unicode.IsUpper(r)
			lower = lower || unicode.IsLower(r)
			digit = digit || unicode.IsDigit(r)
		}
		return
	}
	for _, part := range strings.FieldsFunc(v, func(r rune) bool { return strings.ContainsRune("-_/.:,+=", r) }) {
		if u, l, d := mixed(part); len(part) >= 12 && d && (u || l) && varied(part) {
			return true
		}
	}
	u, l, d := mixed(v)
	return len(v) >= 20 && u && l && d && varied(v) && !secretReference.MatchString(v)
}

// decodeText returns a file's text. UTF-16 (Windows exports) is converted; a
// stray NUL must not hide the rest, so NULs are dropped from anything else.
func decodeText(data []byte) string {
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
			if b == 0 && i%2 == 0 {
				even++
			} else if b == 0 {
				odd++
			}
		}
		switch {
		case odd > len(head)/4 && even < len(head)/50+1:
			order = binary.LittleEndian
		case even > len(head)/4 && odd < len(head)/50+1:
			order = binary.BigEndian
		default:
			return string(bytes.ReplaceAll(data, []byte{0}, nil))
		}
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = order.Uint16(data[2*i:])
	}
	return string(utf16.Decode(units))
}
