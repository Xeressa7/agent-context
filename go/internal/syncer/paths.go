package syncer

import (
	"bytes"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/core"
)

// maxFile keeps a stray dump from making every push fail at the host's limit.
const maxFile = 20 << 20

// neverSync lists what no ignore file may let through: raw session digests,
// locks, logs and temporary files.
func neverSync(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".pending" || part == ".git" {
			return true
		}
	}
	base := path.Base(p)
	for _, suffix := range []string{".lock", ".lck", ".log", ".tmp", ".swp", "~"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return strings.HasPrefix(base, ".ctx-") || strings.HasPrefix(base, ".#") || base == ".DS_Store"
}

// appendOnly files take both sides of a conflict.
func appendOnly(p string) bool {
	base := path.Base(p)
	return strings.HasSuffix("/"+p, "/sessions/capture-log.jsonl") || p == "profil/Son-Oturum.md" ||
		base == ".gitignore" || base == ".gitattributes"
}

var reservedNames = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true}

// portable reports whether every computer can hold this path. One that cannot
// would look deleted there, and the deletion would then travel back.
func portable(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\:*?\"<>|") || !utf8.ValidString(p) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") ||
			strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		stem, _, _ := strings.Cut(strings.ToLower(part), ".")
		if reservedNames[stem] || (len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) &&
			stem[3] >= '0' && stem[3] <= '9') {
			return false
		}
		for _, r := range part {
			if r < 0x20 {
				return false
			}
		}
	}
	return true
}

func isText(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) < 0
}

// toLF is the stored form of a text file.
func toLF(data []byte) []byte {
	if !isText(data) {
		return data
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

func sameText(a, b []byte) bool { return bytes.Equal(toLF(a), toLF(b)) }

// MemoryRoot is the folder prefix ("" or "projects/<id>/") a path belongs to.
func MemoryRoot(p string) string {
	parts := strings.SplitN(p, "/", 3)
	if len(parts) == 3 && parts[0] == brain.ProjectsDir {
		return parts[0] + "/" + parts[1] + "/"
	}
	return ""
}

// conflictPath names the kept copy after its content, so every computer that
// meets the same conflict writes the same file.
func conflictPath(p, oid string) string {
	root := MemoryRoot(p)
	rel := strings.TrimPrefix(p, root)
	if inner, ok := strings.CutPrefix(rel, brain.ConflictsDir+"/"); ok {
		rel = originalOf(inner)
	}
	dir, base := path.Split(rel)
	ext := path.Ext(base)
	if ext == base {
		ext = ""
	}
	return root + brain.ConflictsDir + "/" + dir + strings.TrimSuffix(base, ext) + "." + oid[:10] + ext
}

// originalOf undoes conflictPath's naming for a path below the conflicts folder.
func originalOf(rel string) string {
	dir, base := path.Split(rel)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if i := strings.LastIndex(stem, "."); i > 0 && isHex(stem[i+1:]) {
		return dir + stem[:i] + ext
	}
	if isHex(strings.TrimPrefix(ext, ".")) {
		return dir + stem
	}
	return rel
}

func isHex(s string) bool {
	return len(s) == 10 && strings.Trim(s, "0123456789abcdef") == ""
}

// Conflict is one kept copy waiting to be reconciled.
type Conflict struct {
	Copy     string // relative to the memory
	Original string
}

// isConflictCopy reports a kept copy waiting to be reconciled.
func isConflictCopy(p string) bool {
	return strings.HasPrefix(strings.TrimPrefix(p, MemoryRoot(p)), brain.ConflictsDir+"/")
}

func titleOf(data []byte) string {
	return strings.Join(strings.Fields(core.ParseFrontMatter(string(data))["title"]), " ")
}
