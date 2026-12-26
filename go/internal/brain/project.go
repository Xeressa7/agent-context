package brain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const (
	// ProjectsDir holds one complete project memory per folder.
	ProjectsDir = "projects"
	// ProjectFile identifies a project folder. One file per project, so two
	// machines never edit a shared list.
	ProjectFile = "project.yaml"
	// ConflictsDir keeps the losing side of a merge until an agent reconciles
	// it. It is never indexed or searched.
	ConflictsDir = ".conflicts"
)

// Project is one known project memory.
type Project struct {
	ID      string
	Name    string
	Remotes []string
	Dir     string // physical folder inside the shared repository
	Root    string // this machine's checkout, "" when unknown
}

// Projects lists the known projects in id order.
func Projects(brainDir string) []Project {
	entries, err := os.ReadDir(filepath.Join(brainDir, ProjectsDir))
	if err != nil {
		return nil
	}
	var out []Project
	for _, e := range entries {
		if p, ok := byID(brainDir, e.Name()); ok {
			out = append(out, p)
		}
	}
	return out
}

func byID(brainDir, id string) (Project, bool) {
	dir := filepath.Join(brainDir, ProjectsDir, id)
	raw, err := os.ReadFile(filepath.Join(dir, ProjectFile))
	if id == "" || err != nil {
		return Project{}, false
	}
	p := parseProject(raw)
	p.ID, p.Dir = id, dir
	if p.Name == "" {
		p.Name = id
	}
	return p, true
}

func parseProject(raw []byte) Project {
	var p Project
	for _, line := range strings.Split(string(raw), "\n") {
		key, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		if !ok {
			continue
		}
		switch key {
		case "name":
			if v := strings.Trim(value, `"'`); v != "" {
				p.Name = v
			}
		case "remotes":
			for _, r := range strings.Split(strings.Trim(value, "[]"), ",") {
				if r = strings.Trim(strings.TrimSpace(r), `"'`); r != "" {
					p.Remotes = append(p.Remotes, r)
				}
			}
		}
	}
	return p
}

// Lookup finds the project a directory belongs to by its origin. A checkout
// without one is known only to the machine that created its project.
func Lookup(brainDir, root string) (Project, bool) {
	origin := Origin(root)
	if origin == "" {
		p, ok := byID(brainDir, recordedID(root))
		p.Root = root
		return p, ok && len(p.Remotes) == 0
	}
	for _, p := range Projects(brainDir) {
		if slices.Contains(p.Remotes, origin) {
			p.Root = root
			return p, true
		}
	}
	return Project{}, false
}

// Find resolves a working directory that no manifest covers. Checkouts at or
// above stopAt are ignored ("" searches to the filesystem root). The innermost
// known checkout wins, so a nested repository falls back to its parent.
func Find(brainDir, start, stopAt string) (Project, bool) {
	if brainDir == "" {
		return Project{}, false
	}
	if _, err := os.Stat(filepath.Join(brainDir, ProjectsDir)); err != nil {
		return Project{}, false
	}
	if rel, ok := Within(brainDir, start); ok {
		if stopAt != "" && !lexicallyWithin(brainDir, start) {
			return Project{}, false // reached through a project's link: its manifest decides
		}
		parts := strings.Split(rel, "/")
		if len(parts) >= 2 && parts[0] == ProjectsDir {
			p, ok := byID(brainDir, parts[1])
			if ok {
				p.Root = recordedRoot(parts[1])
			}
			return p, ok
		}
		return Project{}, false
	}
	for _, root := range GitRoots(brainDir, start) {
		if stopAt != "" {
			if _, below := Within(stopAt, root); !below {
				break
			}
		}
		if p, ok := Lookup(brainDir, root); ok {
			Record(root, p.ID)
			return p, true
		}
	}
	return Project{}, false
}

func lexicallyWithin(root, path string) bool {
	a, errA := filepath.Abs(root)
	b, errB := filepath.Abs(path)
	if errA != nil || errB != nil {
		return false
	}
	rel, err := filepath.Rel(a, b)
	return err == nil && filepath.IsLocal(rel)
}

// AddRemote makes another repository part of a project. Only a person decides
// this; nothing is added on its own.
func AddRemote(brainDir, id, raw string) (string, error) {
	remote := NormalizeRemote(raw)
	if remote == "" || !shareable(remote) {
		return "", fmt.Errorf("uzak adres taninmadi")
	}
	for _, p := range Projects(brainDir) {
		if slices.Contains(p.Remotes, remote) {
			if p.ID == id {
				return remote, nil
			}
			return "", fmt.Errorf("%s zaten %s projesinde", remote, p.ID)
		}
	}
	p, ok := byID(brainDir, id)
	if !ok {
		return "", fmt.Errorf("proje yok: %s", id)
	}
	file := filepath.Join(p.Dir, ProjectFile)
	text, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, withRemotes(text, append(p.Remotes, remote)), 0o644); err != nil {
		return "", err
	}
	return remote, os.Rename(tmp, file)
}

// withRemotes rewrites the remotes line: sorted, no duplicates.
func withRemotes(raw []byte, remotes []string) []byte {
	sort.Strings(remotes)
	var list []string
	for i, r := range remotes {
		if i == 0 || r != remotes[i-1] {
			list = append(list, r)
		}
	}
	line := "remotes: [" + strings.Join(list, ", ") + "]"
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "remotes:") {
			lines[i] = line
			return []byte(strings.Join(lines, "\n") + "\n")
		}
	}
	return []byte(strings.Join(append(lines, line), "\n") + "\n")
}

// MergeProjectFiles combines two versions of an identity file: keep's own
// lines, everybody's remotes.
func MergeProjectFiles(keep, other []byte) []byte {
	return withRemotes(keep, append(FileRemotes(keep), FileRemotes(other)...))
}

// FileRemotes reads the remotes out of an identity file.
func FileRemotes(raw []byte) []string { return parseProject(raw).Remotes }

// AlternativeID is the folder a project moves to when its first choice turns
// out to be another project's.
func AlternativeID(remote string) string {
	parts := strings.Split(remote, "/")
	if len(parts) < 3 {
		return slug(remote)
	}
	return slug(parts[len(parts)-2] + "-" + parts[len(parts)-1])
}

// MainRemote is the remote a folder was named after.
func MainRemote(id string, remotes []string) string {
	for _, r := range remotes {
		if slug(r[strings.LastIndex(r, "/")+1:]) == id || AlternativeID(r) == id {
			return r
		}
	}
	return remotes[0]
}

// Candidate is the git project around start that has no memory yet, with the
// folder it would get. Nothing is created in the shared repository.
func Candidate(brainDir, start string) (Project, bool) {
	if brainDir == "" {
		return Project{}, false
	}
	roots := GitRoots(brainDir, start)
	if len(roots) == 0 {
		return Project{}, false
	}
	root := roots[0]
	if _, known := Lookup(brainDir, root); known {
		return Project{}, false
	}
	p := newProject(brainDir, root, "")
	Record(root, p.ID)
	return p, true
}

// Ensure returns the project for root, creating its folder and identity file
// when it has none. The caller adds the memory skeleton.
func Ensure(brainDir, root, name string) (Project, bool, error) {
	if brainDir == "" {
		return Project{}, false, errors.New("no shared memory")
	}
	if p, ok := Lookup(brainDir, root); ok {
		Record(root, p.ID)
		return p, false, nil
	}
	p := newProject(brainDir, root, name)
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return p, false, err
	}
	text := "name: " + p.Name + "\nremotes: [" + strings.Join(p.Remotes, ", ") + "]\n"
	if err := os.WriteFile(filepath.Join(p.Dir, ProjectFile), []byte(text), 0o644); err != nil {
		return p, false, err
	}
	Record(root, p.ID)
	return p, true, nil
}

func newProject(brainDir, root, name string) Project {
	origin := Origin(root)
	repo := filepath.Base(root)
	identity := Physical(root)
	var remotes []string
	if origin != "" {
		repo = origin[strings.LastIndex(origin, "/")+1:]
		identity = origin
		remotes = []string{origin}
	}
	if name == "" {
		name = repo
	}
	sum := sha256.Sum256([]byte(identity))
	base := slug(repo)
	candidates := []string{base}
	if origin != "" {
		candidates = append(candidates, AlternativeID(origin))
	}
	candidates = append(candidates, base+"-"+hex.EncodeToString(sum[:3]))
	id := candidates[len(candidates)-1]
	for _, c := range candidates {
		if idFree(brainDir, c, root) {
			id = c
			break
		}
	}
	return Project{ID: id, Name: strings.Join(strings.Fields(name), " "), Remotes: remotes,
		Dir: filepath.Join(brainDir, ProjectsDir, id), Root: root}
}

// idFree: a folder without an identity file is free only for the checkout it
// was offered to; an agent may already have written the first note there.
func idFree(brainDir, id, root string) bool {
	dir := filepath.Join(brainDir, ProjectsDir, id)
	if _, err := os.Stat(filepath.Join(dir, ProjectFile)); err == nil {
		return false
	}
	if _, err := os.Stat(dir); err != nil {
		return true // a name must not depend on what this machine looked at before
	}
	owner := recordedRoot(id)
	return owner == "" || SameDir(owner, root)
}

var notSlug = regexp.MustCompile(`[^a-z0-9_]+`)

func slug(s string) string {
	folded := strings.Map(func(r rune) rune {
		if r == 'ı' {
			return 'i'
		}
		if r >= 0x300 && r < 0x370 {
			return -1
		}
		return r
	}, norm.NFKD.String(strings.ToLower(s)))
	out := strings.Trim(notSlug.ReplaceAllString(folded, "-"), "-")
	if out == "" {
		return "project"
	}
	return out
}

// ---------------------------------------------------------------- local state

// StateDir holds what only this machine knows. Paths live here and never in
// the shared repository.
func StateDir() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "agent-memory", "state")
}

type checkout struct {
	Path string `json:"path"`
	ID   string `json:"id"`
}

func checkoutFile(root string) string {
	dir := StateDir()
	if dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(Physical(root))))
	return filepath.Join(dir, "checkouts", hex.EncodeToString(sum[:8])+".json")
}

// Record remembers a checkout; one file each, so concurrent hooks never lose
// each other's entry. Failure only costs a lookup.
func Record(root, id string) {
	file := checkoutFile(root)
	if file == "" || recordedID(root) == id {
		return
	}
	raw, err := json.Marshal(checkout{Path: Physical(root), ID: id})
	if err != nil || os.MkdirAll(filepath.Dir(file), 0o700) != nil {
		return
	}
	_ = os.WriteFile(file, raw, 0o600)
}

func readCheckout(file string) (checkout, bool) {
	var c checkout
	raw, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Path == "" {
		return c, false
	}
	return c, true
}

func recordedID(root string) string {
	c, ok := readCheckout(checkoutFile(root))
	if !ok || !SameDir(c.Path, root) {
		return ""
	}
	return c.ID
}

// Checkouts lists the recorded checkouts that still exist, by path.
func Checkouts() map[string]string {
	files, _ := filepath.Glob(filepath.Join(StateDir(), "checkouts", "*.json"))
	out := map[string]string{}
	for _, f := range files {
		if c, ok := readCheckout(f); ok {
			if info, err := os.Stat(c.Path); err == nil && info.IsDir() {
				out[c.Path] = c.ID
			}
		}
	}
	return out
}

func recordedRoot(id string) string {
	var paths []string
	for path, have := range Checkouts() {
		if have == id {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}
