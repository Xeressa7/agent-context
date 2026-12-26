package brain

import (
	"os"
	"path/filepath"
	"strings"
)

// Link makes the project's memory folder reachable at link. Anything already
// there is left alone, whatever it is.
func Link(p Project, link string) error {
	if _, err := os.Lstat(link); err == nil {
		return os.ErrExist
	}
	if err := makeLink(p.Dir, link); err != nil {
		return err
	}
	excludeLink(link)
	return nil
}

// excludeLink keeps the link out of the project's own repository through
// info/exclude, so no tracked file changes. No trailing slash: git treats a
// symlink as a file, and a directory pattern would not match it.
func excludeLink(link string) {
	root := filepath.Dir(link)
	for gitDirOf(root) == "" {
		parent := filepath.Dir(root)
		if parent == root {
			return
		}
		root = parent
	}
	rel, err := filepath.Rel(root, link)
	if err != nil {
		return
	}
	line := "/" + filepath.ToSlash(rel)
	file := filepath.Join(commonGitDir(gitDirOf(root)), "info", "exclude")
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return
	}
	text := string(raw)
	for _, have := range strings.Split(text, "\n") {
		if strings.TrimSpace(have) == line {
			return
		}
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if os.MkdirAll(filepath.Dir(file), 0o755) == nil {
		_ = os.WriteFile(file, []byte(text+line+"\n"), 0o644)
	}
}

// LinkState describes a project's memory folder for the health check:
// "link", "missing", "directory" or "other".
func LinkState(p Project, link string) string {
	info, err := os.Lstat(link)
	if err != nil {
		return "missing"
	}
	if SameDir(link, p.Dir) {
		return "link"
	}
	if info.IsDir() {
		return "directory"
	}
	return "other"
}
