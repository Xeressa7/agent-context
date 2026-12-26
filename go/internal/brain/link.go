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

// linkTarget is where a link of ours points: a folder name under projects/,
// also when that folder is gone. ok is false for anything else.
func linkTarget(brainDir, link string) (id string, ok bool) {
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return "", false
	}
	target, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	rel, inside := Within(brainDir, target)
	id, inProjects := strings.CutPrefix(rel, ProjectsDir+"/")
	return id, inside && inProjects && !strings.Contains(id, "/")
}

// Repoint corrects a link into projects/ after its folder was renamed or
// merged into another. A link leading anywhere else is not ours.
func Repoint(brainDir string, p Project, link string) bool {
	id, ours := linkTarget(brainDir, link)
	if !ours || id == p.ID {
		return ours
	}
	if os.Remove(link) != nil { // removes the link, never what it points to
		return false
	}
	return makeLink(p.Dir, link) == nil
}

// RepointAll corrects the links of every checkout this machine knows.
func RepointAll(brainDir, linkName string) {
	for root := range Checkouts() {
		link := filepath.Join(root, linkName)
		if _, ours := linkTarget(brainDir, link); !ours {
			continue
		}
		if p, ok := Lookup(brainDir, root); ok {
			Repoint(brainDir, p, link)
			Record(root, p.ID)
		}
	}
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
