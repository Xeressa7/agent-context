// Package store is the filesystem layer: it finds the manifest, reads the
// memory's own settings, and walks the note tree. Everything language-neutral
// about behaviour lives in internal/core; this package only decides WHICH bytes
// core gets to see.
package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/core"
)

// ManifestName is the consumer repo's pointer at its memory.
const ManifestName = "context.yaml"

// Value is one manifest entry. The format is a flat `key: value` file with at
// most one level of indentation, so three shapes cover it: a scalar, a bracket
// list, and a nested block. A key with an empty value parses as an empty block,
// matching the Python reader.
type Value struct {
	Text   string
	Items  []string
	Fields map[string]Value
	// FieldOrder keeps nested keys in file order. Python dicts preserve
	// insertion order and `ctx doctor` prints a manifest value through repr(),
	// so a Go map's random iteration would produce a different report for the
	// same file.
	FieldOrder []string
	IsList     bool
}

// Manifest is a parsed manifest file.
type Manifest map[string]Value

// Str returns a scalar entry, or "" when the key is absent or not a scalar.
func (m Manifest) Str(key string) string {
	v, ok := m[key]
	if !ok || v.IsList {
		return ""
	}
	return v.Text
}

// List returns a list entry. A bracket list is used as-is; a scalar is split on
// commas, so `scope: a, b` and `scope: [a, b]` mean the same thing. Without
// this, "server, worker" would be taken as ONE tag and scope matching would
// fail silently.
func (m Manifest) List(key string) []string {
	v, ok := m[key]
	if !ok {
		return nil
	}
	if v.IsList {
		out := make([]string, 0, len(v.Items))
		for _, item := range v.Items {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return core.SplitList(v.Text)
}

// Int returns an integer entry, falling back to def when absent or unreadable.
func (m Manifest) Int(key string, def int) int {
	raw := strings.TrimSpace(m.Str(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

// ParseManifest reads the flat `key: value` format with one level of nesting.
//
// Comment stripping is naive by design (everything after the first '#' goes):
// list items may be quoted, but a '#' inside a value is not treated as data.
func ParseManifest(text string) Manifest {
	data := Manifest{}
	parent := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(strings.SplitN(raw, "#", 2)[0], " \t\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		indented := line[0] == ' ' || line[0] == '\t'
		if !strings.Contains(line, ":") {
			continue
		}
		key, rest, _ := strings.Cut(strings.TrimSpace(line), ":")
		key, rest = strings.TrimSpace(key), strings.TrimSpace(rest)

		value := Value{Text: rest}
		if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
			value.IsList = true
			// Not tarafıyla aynı kural: tırnak dışı virgüllerde böl, tırnakları
			// çöz. Ham Split(",") `['alpha, beta']` öğesini ikiye bölüp
			// Visible eşleşmesini sessizce bozuyordu.
			value.Items = core.SplitList(rest[1 : len(rest)-1])
		}

		if indented && parent != "" {
			outer := data[parent]
			if outer.Fields == nil {
				outer.Fields = map[string]Value{}
			}
			if _, seen := outer.Fields[key]; !seen {
				outer.FieldOrder = append(outer.FieldOrder, key)
			}
			outer.Fields[key] = value
			data[parent] = outer
			continue
		}
		parent = key
		if rest == "" {
			value = Value{Fields: map[string]Value{}}
		}
		data[key] = value
	}
	return data
}

// ReadManifest parses a manifest file from disk.
func ReadManifest(path string) (Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseManifest(decode(raw)), nil
}

// FindManifest walks up from start looking for context.yaml, returning "" when
// there is none.
func FindManifest(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for {
		candidate := filepath.Join(dir, ManifestName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Context is a resolved manifest: where it was found, what it said, and the
// absolute path to the memory it points at.
type Context struct {
	ManifestPath string // "" for the global layer: it has no manifest
	Data         Manifest
	MemoryPath   string
	Layer        string // LayerProject | LayerGlobal
	// Personal is `kind: personal` on the memory: no code to go stale
	// against, no consumers, no scope, no code-dirtiness capture gate.
	Personal bool
	// Root is the project's checkout when there is no manifest.
	Root string
}

// LoadContext resolves the PRIMARY layer for a starting directory ("" means
// the working directory): the nearest manifest's memory, or — when there is no
// manifest above — the global layer. A manifest that points at the global
// memory itself (the pre-layer `~/context.yaml` fallback) resolves to the
// global layer too, so one memory never has two personalities.
//
// Both failures are user errors, not internal ones, so they carry the message
// the CLI prints.
func LoadContext(start string) (Context, error) {
	ctx, err := loadProject(start)
	var none noManifestError
	if errors.As(err, &none) {
		if g, ok := GlobalContext(); ok {
			return g, nil
		}
	}
	return ctx, err
}

// noManifestError keeps the message the CLI prints unchanged while letting
// LoadContext tell "no manifest" from "broken manifest".
type noManifestError struct{ msg string }

func (e noManifestError) Error() string { return e.msg }

// loadProject is the manifest walk alone.
func loadProject(start string) (Context, error) {
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return Context{}, err
		}
		start = wd
	}
	path := FindManifest(start)
	stopAt := ""
	if path != "" {
		stopAt = filepath.Dir(path)
	}
	// A checkout nested below the manifest may have its own memory.
	if p, ok := brain.Find(GlobalMemory(), start, stopAt); ok {
		return brainContext(p), nil
	}
	if path == "" {
		return Context{}, noManifestError{fmt.Sprintf("%s bulunamadi (%s'den yukari arandi)", ManifestName, start)}
	}
	data, err := ReadManifest(path)
	if err != nil {
		return Context{}, err
	}
	rel := data.Str("memory_path")
	if rel == "" {
		return Context{}, fmt.Errorf("%s icinde memory_path yok", path)
	}
	memory := ManifestMemory(path, data)
	brain.AdoptNested(GlobalMemory(), start, stopAt, memory)
	if g, ok := GlobalContext(); ok && samePath(g.MemoryPath, memory) {
		// Aynı hafıza iki farklı yazımla gösterilebilir (symlink vs gerçek
		// dizin); manifestin çözdüğü yolu koru ki tarama kökü doğru olsun.
		g.MemoryPath = memory
		return g, nil
	}
	return Context{ManifestPath: path, Data: data, MemoryPath: memory,
		Layer: LayerProject, Personal: IsPersonal(memory)}, nil
}

// MemoryPathFor resolves a manifest's memory_path: absolute as written,
// relative to the manifest's directory otherwise. ONE place, because doctor
// rebuilt it with a bare Join and turned an absolute memory_path into
// "<manifest dir>/<absolute path>" (found 2026-11-25).
func MemoryPathFor(manifestPath, rel string) string {
	memory := filepath.FromSlash(rel)
	if !filepath.IsAbs(memory) {
		memory = filepath.Join(filepath.Dir(manifestPath), memory)
	}
	if abs, err := filepath.Abs(memory); err == nil {
		return abs
	}
	return memory
}

// samePath reports whether two paths point at the same file/directory.
//
// Why not EqualFold: on Linux "Mem" and "mem" are two DIFFERENT directories,
// while a symlink and its target are the SAME directory spelled two ways. The
// filesystem already knows the answer, so ask it (os.SameFile) whenever both
// paths exist; only fall back to cleaned absolute paths when they don't — and
// only Windows may fold case there, because its filesystem is case-insensitive.
func samePath(a, b string) bool {
	return samePathFold(a, b, runtime.GOOS == "windows")
}

// samePathFold is samePath with the platform rule passed in, so the Windows
// branch can be tested on any OS.
func samePathFold(a, b string, fold bool) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(fa, fb)
	}
	ca, cb := cleanAbs(a), cleanAbs(b)
	if fold {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func cleanAbs(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

// Truthy reports whether an entry would be truthy in Python: a missing key, an
// empty string, an empty list and an empty block are all false.
func (m Manifest) Truthy(key string) bool {
	v, ok := m[key]
	if !ok {
		return false
	}
	if v.IsList {
		return len(v.Items) > 0
	}
	if v.Fields != nil {
		return len(v.Fields) > 0
	}
	return v.Text != ""
}

// Repr renders an entry the way Python's repr() does. `ctx doctor` prints
// manifest values through it, and the two implementations are compared
// verbatim, so the quoting rules have to match rather than merely look similar.
func (m Manifest) Repr(key string) string {
	v, ok := m[key]
	if !ok {
		return "None"
	}
	switch {
	case v.IsList:
		parts := make([]string, 0, len(v.Items))
		for _, item := range v.Items {
			parts = append(parts, PyRepr(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case v.Fields != nil:
		parts := make([]string, 0, len(v.FieldOrder))
		for _, k := range v.FieldOrder {
			inner := v.Fields[k]
			parts = append(parts, PyRepr(k)+": "+Manifest{k: inner}.Repr(k))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return PyRepr(v.Text)
	}
}

// PyRepr quotes a string the way Python's repr() does: single quotes, switching
// to double quotes when the value itself contains a single quote.
func PyRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}

// RepoScope is the consuming repo's scope: the `scope` list, falling back to the
// retired single-valued `role` field.
func RepoScope(m Manifest) []string {
	if scope := m.List("scope"); len(scope) > 0 {
		return scope
	}
	if role := strings.TrimSpace(m.Str("role")); role != "" {
		return []string{role}
	}
	return nil
}
