// Package brain knows the layout of the one shared memory repository: which
// folder belongs to which project, how a working directory maps to it, and
// what this machine alone remembers about it.
package brain

import (
	"os"
	"path/filepath"
	"strings"
)

// Physical resolves every link in a path, Windows junctions included.
// filepath.EvalSymlinks leaves junctions alone, and git run through one walks
// up the TEXTUAL parents — it would find the project's repository, not the
// memory's.
func Physical(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	for i := 0; i < 40; i++ {
		next, changed := resolveFirstLink(abs)
		if !changed {
			break
		}
		abs = next
	}
	return abs
}

func resolveFirstLink(abs string) (string, bool) {
	vol := filepath.VolumeName(abs)
	cur := vol + string(filepath.Separator)
	parts := strings.Split(strings.Trim(abs[len(vol):], string(filepath.Separator)), string(filepath.Separator))
	for i, part := range parts {
		if part == "" {
			continue
		}
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if err != nil {
			return abs, false
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if target, err := os.Readlink(next); err == nil {
				if !filepath.IsAbs(target) {
					target = filepath.Join(cur, target)
				}
				return filepath.Join(append([]string{target}, parts[i+1:]...)...), true
			}
		}
		cur = next
	}
	return abs, false
}

// SameDir reports whether two paths name the same directory, links resolved.
func SameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// Within returns path relative to root (slashes), after resolving links on
// both sides; ok is false when path is not strictly inside root.
func Within(root, path string) (string, bool) {
	rel, err := filepath.Rel(Physical(root), Physical(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}
