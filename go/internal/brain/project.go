package brain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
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
	if err != nil {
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

// Lookup finds the project a directory belongs to. A shared remote decides;
// then what this machine recorded for a checkout without one; a bare name
// (from a manifest) only when no remote could contradict it.
func Lookup(brainDir, root, name string) (Project, bool) {
	projects := Projects(brainDir)
	if len(projects) == 0 {
		return Project{}, false
	}
	remotes := Remotes(root)
	have := map[string]bool{}
	for _, r := range remotes {
		have[r] = true
	}
	for _, p := range projects {
		for _, r := range p.Remotes {
			if have[r] {
				p.Root = root
				return p, true
			}
		}
	}
	if id := recordedID(root); id != "" {
		if p, ok := byID(brainDir, id); ok && len(p.Remotes) == 0 {
			p.Root = root
			return p, true
		}
	}
	if name != "" {
		for _, p := range projects {
			if (p.Name == name || p.ID == name) && (len(recordable(remotes)) == 0 || len(p.Remotes) == 0) {
				p.Root = root
				return p, true
			}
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
	var nested []string
	for _, root := range rootsBelow(brainDir, start, stopAt) {
		if p, ok := Lookup(brainDir, root, ""); ok {
			Record(root, p.ID)
			adopt(brainDir, p, nested)
			return p, true
		}
		nested = append(nested, root)
	}
	return Project{}, false
}

func rootsBelow(brainDir, start, stopAt string) []string {
	var out []string
	for _, root := range GitRoots(brainDir, start) {
		if stopAt != "" {
			if _, below := Within(stopAt, root); !below {
				break
			}
		}
		out = append(out, root)
	}
	return out
}

// AdoptNested records the checkouts between start and a manifest's folder as
// parts of the manifest's project.
func AdoptNested(brainDir, start, manifestDir, memory string) {
	if brainDir == "" {
		return
	}
	rel, ok := Within(brainDir, memory)
	if id, inProjects := strings.CutPrefix(rel, ProjectsDir+"/"); ok && inProjects && !strings.Contains(id, "/") {
		if p, ok := byID(brainDir, id); ok {
			adopt(brainDir, p, rootsBelow(brainDir, start, manifestDir))
		}
	}
}

// adopt adds the remotes of nested repositories that use their parent's
// memory, so a clone of one elsewhere finds the same project. Only the
// project's own account counts: a vendored third-party clone is not a part.
func adopt(brainDir string, p Project, nested []string) {
	accounts := map[string]bool{}
	for _, r := range p.Remotes {
		accounts[account(r)] = true
	}
	var add []string
	for _, root := range nested {
		for _, r := range recordable(Remotes(root)) {
			if accounts[account(r)] {
				add = append(add, r)
			}
		}
	}
	if len(add) == 0 {
		return
	}
	for _, other := range Projects(brainDir) {
		for _, r := range other.Remotes {
			add = without(add, r) // taken, by this project or another
		}
	}
	if len(add) == 0 {
		return
	}
	file := filepath.Join(p.Dir, ProjectFile)
	raw, err := os.ReadFile(file)
	if err != nil {
		return
	}
	tmp := file + ".tmp"
	if os.WriteFile(tmp, withRemotes(raw, append(add, p.Remotes...)), 0o644) == nil {
		if os.Rename(tmp, file) != nil {
			os.Remove(tmp)
		}
	}
}

func without(list []string, drop string) []string {
	out := list[:0]
	for _, s := range list {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

// account is a remote's host/owner.
func account(remote string) string {
	parts := strings.SplitN(remote, "/", 3)
	if len(parts) < 3 {
		return remote
	}
	return parts[0] + "/" + parts[1]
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

func lexicallyWithin(root, path string) bool {
	a, errA := filepath.Abs(root)
	b, errB := filepath.Abs(path)
	if errA != nil || errB != nil {
		return false
	}
	rel, err := filepath.Rel(a, b)
	return err == nil && filepath.IsLocal(rel)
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
	if _, known := Lookup(brainDir, root, ""); known {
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
	if p, ok := Lookup(brainDir, root, name); ok {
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
	remotes := remoteMap(root)
	main := remotes["origin"]
	usable := recordable(Remotes(root))
	if len(recordable([]string{main})) == 0 {
		main = ""
	}
	if main == "" && len(usable) > 0 {
		main = usable[0]
	}
	// An upstream belongs to someone else and may be a project of its own.
	var all []string
	for _, r := range usable {
		if account(r) == account(main) {
			all = append(all, r)
		}
	}
	repo := filepath.Base(root)
	owner := ""
	if main != "" {
		parts := strings.Split(main, "/")
		repo, owner = parts[len(parts)-1], parts[len(parts)-2]
	}
	if name == "" {
		name = repo
	}
	identity := main
	if identity == "" {
		identity = Physical(root)
	}
	sum := sha256.Sum256([]byte(identity))
	base := slug(repo)
	candidates := []string{base}
	if owner != "" {
		candidates = append(candidates, AlternativeID(main))
	}
	candidates = append(candidates, base+"-"+hex.EncodeToString(sum[:3]))
	id := candidates[len(candidates)-1]
	for _, c := range candidates {
		if idFree(brainDir, c, root) {
			id = c
			break
		}
	}
	return Project{ID: id, Name: strings.Join(strings.Fields(name), " "), Remotes: all,
		Dir: filepath.Join(brainDir, ProjectsDir, id), Root: root}
}

// idFree: a folder without an identity file is free only for the checkout it
// was offered to; an agent may already have written the first note there.
func idFree(brainDir, id, root string) bool {
	dir := filepath.Join(brainDir, ProjectsDir, id)
	if _, err := os.Stat(filepath.Join(dir, ProjectFile)); err == nil {
		return false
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
