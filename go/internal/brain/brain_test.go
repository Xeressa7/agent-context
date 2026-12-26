package brain

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNormalizeRemote(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/Me/Repo.git":              "github.com/me/repo",
		"https://user:ghp_token@github.com/me/repo":   "github.com/me/repo",
		"https://ghp_token@github.com/me/repo.git/":   "github.com/me/repo",
		"git@github.com:me/repo.git":                  "github.com/me/repo",
		"ssh://git@github.com:22/me/repo.git":         "github.com/me/repo",
		"ssh://git@gitlab.example.com/group/sub/repo": "gitlab.example.com/group/sub/repo",
		"http://10.0.0.2:3000/me/repo.git":            "10.0.0.2/me/repo",
		`C:\Users\me\repo`:                            "",
		"C:/Users/me/repo":                            "",
		"/home/me/repo.git":                           "",
		"../repo":                                     "",
		"file:///home/me/repo":                        "",
		"https://github.com/me/repo?token=abc":        "github.com/me/repo",
		"https://github.com/me/re po":                 "",
		"":                                            "",
	} {
		if got := NormalizeRemote(raw); got != want {
			t.Errorf("%q = %q, want %q", raw, got, want)
		}
	}
	if shareable("10.0.0.2/me/repo") || shareable("box/me/repo") || !shareable("github.com/me/repo") {
		t.Error("shareable")
	}
}

// machine is one computer: its own home, state and clone of the memory. The
// temp dir is moved aside because projects inside it are ignored on purpose.
type machine struct {
	t     *testing.T
	home  string
	brain string
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	home := Physical(t.TempDir())
	m := &machine{t: t, home: home, brain: filepath.Join(home, ".memory")}
	os.MkdirAll(filepath.Join(home, "tmp"), 0o755)
	os.MkdirAll(filepath.Join(m.brain, ProjectsDir), 0o755)
	m.use()
	m.git(m.brain, "init", "-q")
	return m
}

func (m *machine) use() {
	for _, k := range []string{"HOME", "USERPROFILE"} {
		m.t.Setenv(k, m.home)
	}
	for _, k := range []string{"TMP", "TEMP", "TMPDIR"} {
		m.t.Setenv(k, filepath.Join(m.home, "tmp"))
	}
	m.t.Setenv("XDG_DATA_HOME", filepath.Join(m.home, "data"))
	m.t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(m.home, "none"))
}

func (m *machine) git(dir string, args ...string) {
	m.t.Helper()
	args = append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "protocol.file.allow=always"}, args...)
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		m.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (m *machine) repo(path, remote string) string {
	dir := filepath.Join(m.home, filepath.FromSlash(path))
	os.MkdirAll(dir, 0o755)
	m.git(dir, "init", "-q")
	if remote != "" {
		m.git(dir, "remote", "add", "origin", remote)
	}
	return dir
}

func (m *machine) known(id string, remotes ...string) {
	dir := filepath.Join(m.brain, ProjectsDir, id)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, ProjectFile), []byte("name: "+id+"\nremotes: ["+strings.Join(remotes, ", ")+"]\n"), 0o644)
}

func (m *machine) find(dir string) string {
	p, _ := Find(m.brain, dir, "")
	return p.ID
}

func (m *machine) remotesOf(id string) string {
	p, _ := byID(m.brain, id)
	return strings.Join(p.Remotes, " ")
}

func TestIdentityIsTheRemote(t *testing.T) {
	a := newMachine(t)
	rootA := a.repo("Dev/agent-context", "https://github.com/Me/agent-context.git")
	first, created, err := Ensure(a.brain, rootA, "")
	if err != nil || !created || first.ID != "agent-context" {
		t.Fatalf("%+v %v %v", first, created, err)
	}
	b := newMachine(t)
	rootB := b.repo("src/agent_context", "git@github.com:me/agent-context.git")
	second, created, err := Ensure(b.brain, rootB, "")
	if err != nil || !created || second.ID != first.ID || second.Name != first.Name {
		t.Errorf("another folder name gave %+v, want %+v", second, first)
	}
	x, _ := os.ReadFile(filepath.Join(a.brain, "projects/agent-context/project.yaml"))
	y, _ := os.ReadFile(filepath.Join(b.brain, "projects/agent-context/project.yaml"))
	if string(x) != string(y) || strings.Contains(string(x), "Dev") {
		t.Errorf("identity files differ:\n%s\n%s", x, y)
	}
	if again, created, _ := Ensure(b.brain, rootB, ""); created || again.ID != second.ID {
		t.Error("not idempotent")
	}
}

func TestEnterThroughLink(t *testing.T) {
	m := newMachine(t)
	real := m.repo("disk/repo", "https://github.com/me/tool")
	m.known("tool", "github.com/me/tool")
	link := filepath.Join(m.home, "work")
	if err := makeLink(real, link); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(link, "sub")
	os.MkdirAll(sub, 0o755)
	for _, dir := range []string{real, link, sub} {
		if got := m.find(dir); got != "tool" {
			t.Errorf("%s -> %q", dir, got)
		}
	}
	// A folder deep inside the memory, reached by its own path.
	if got := m.find(filepath.Join(m.brain, "projects", "tool")); got != "tool" {
		t.Errorf("inside the memory: %q", got)
	}
}

// A repository inside a known project uses the parent's memory by position;
// nothing is written down, so the same clone elsewhere is a stranger.
func TestNestedRepositories(t *testing.T) {
	m := newMachine(t)
	m.known("app", "github.com/me/app")
	m.known("other", "github.com/me/other")
	parent := m.repo("app", "https://github.com/me/app")
	server := m.repo("app/server", "git@github.com:me/app-server.git")
	vendor := m.repo("app/vendor/lib", "https://github.com/someone/lib")
	other := m.repo("app/other", "https://github.com/me/other")
	before, _ := os.ReadFile(filepath.Join(m.brain, "projects/app/project.yaml"))
	if m.find(server) != "app" || m.find(vendor) != "app" || m.find(other) != "other" || m.find(parent) != "app" {
		t.Errorf("server=%q vendor=%q other=%q", m.find(server), m.find(vendor), m.find(other))
	}
	if after, _ := os.ReadFile(filepath.Join(m.brain, "projects/app/project.yaml")); string(after) != string(before) {
		t.Errorf("recorded: %s", after)
	}
	clone := m.repo("elsewhere/srv", "https://github.com/me/app-server")
	if got := m.find(clone); got != "" {
		t.Errorf("claimed by %q", got)
	}
	// Until a person says so.
	if _, err := AddRemote(m.brain, "app", "git@github.com:me/app-server.git"); err != nil {
		t.Fatal(err)
	}
	if got := m.find(clone); got != "app" || m.remotesOf("app") != "github.com/me/app github.com/me/app-server" {
		t.Errorf("%q %q", got, m.remotesOf("app"))
	}
	for id, raw := range map[string]string{"other": "https://github.com/me/app-server", "app": "/home/me/x"} {
		if _, err := AddRemote(m.brain, id, raw); err == nil {
			t.Errorf("%s accepted %s", id, raw)
		}
	}
}

// Only `origin` says whose project a checkout is.
func TestOtherRemotesAndNamesDoNotBind(t *testing.T) {
	m := newMachine(t)
	m.known("tool", "github.com/orig/tool")
	fork := m.repo("tool", "https://github.com/me/tool")
	m.git(fork, "remote", "add", "upstream", "https://github.com/orig/tool")
	if got := m.find(fork); got != "" {
		t.Errorf("bound to %q by the upstream or the folder name", got)
	}
	p, _, err := Ensure(m.brain, fork, "tool")
	if err != nil || p.ID != "me-tool" || strings.Join(p.Remotes, " ") != "github.com/me/tool" {
		t.Errorf("%+v %v", p, err)
	}
	// Another repository cloned to a path that once had no origin.
	local := m.repo("x", "")
	q, _, _ := Ensure(m.brain, local, "")
	m.git(local, "remote", "add", "origin", "https://github.com/me/else")
	if got := m.find(local); got == q.ID {
		t.Error("a remembered path beat the origin")
	}
}

func TestWorktreeAndSubmodule(t *testing.T) {
	m := newMachine(t)
	m.known("app", "github.com/me/app")
	app := m.repo("app", "https://github.com/me/app")
	m.git(app, "commit", "-q", "--allow-empty", "-m", "x")
	wt := filepath.Join(m.home, "wt", "feature")
	m.git(app, "worktree", "add", "-q", wt)
	if got := m.find(wt); got != "app" {
		t.Errorf("worktree: %q", got)
	}
	src := m.repo("src", "")
	m.git(src, "commit", "-q", "--allow-empty", "-m", "x")
	m.git(app, "submodule", "add", "-q", filepath.ToSlash(src), "part")
	if got := m.find(filepath.Join(app, "part")); got != "app" {
		t.Errorf("submodule: %q", got)
	}
	m.known("part", "github.com/me/part")
	m.git(filepath.Join(app, "part"), "remote", "set-url", "origin", "https://github.com/me/part.git")
	if got := m.find(filepath.Join(app, "part")); got != "part" {
		t.Errorf("submodule with a project of its own: %q", got)
	}
}

// The folder was renamed by a merge; the link follows it.
func TestLinkFollowsRenamedFolder(t *testing.T) {
	m := newMachine(t)
	root := m.repo("app", "https://github.com/me/app")
	m.known("app", "github.com/me/app")
	p, _ := Find(m.brain, root, "")
	link := filepath.Join(root, ".memory")
	if err := Link(p, link); err != nil {
		t.Fatal(err)
	}
	for _, leftover := range []bool{false, true} {
		if err := os.Rename(p.Dir, filepath.Join(m.brain, ProjectsDir, "me-app")); err != nil {
			t.Fatal(err)
		}
		if leftover { // somebody else's project now has the old name
			m.known("app", "github.com/work/app")
		}
		RepointAll(m.brain, ".memory")
		if !SameDir(link, filepath.Join(m.brain, ProjectsDir, "me-app")) {
			t.Errorf("leftover=%v: link leads to %s", leftover, Physical(link))
		}
		os.RemoveAll(filepath.Join(m.brain, ProjectsDir, "app"))
		os.Rename(filepath.Join(m.brain, ProjectsDir, "me-app"), p.Dir)
		RepointAll(m.brain, ".memory")
	}
	elsewhere := filepath.Join(m.repo("app2", "https://github.com/me/app"), ".memory")
	target := filepath.Join(m.home, "baska")
	os.MkdirAll(target, 0o755)
	makeLink(target, elsewhere)
	m.find(filepath.Dir(elsewhere))
	RepointAll(m.brain, ".memory")
	if !SameDir(elsewhere, target) {
		t.Error("a foreign link was changed")
	}
}

func TestCollisionsAndRepositoriesWithoutRemote(t *testing.T) {
	m := newMachine(t)
	one, _, _ := Ensure(m.brain, m.repo("a/tool", "https://github.com/me/tool"), "")
	two, _, _ := Ensure(m.brain, m.repo("b/tool", "https://github.com/work/tool"), "")
	local := m.repo("c/tool", "")
	three, _, _ := Ensure(m.brain, local, "")
	if one.ID != "tool" || two.ID != "work-tool" || three.ID == one.ID || three.ID == two.ID {
		t.Errorf("ids: %s %s %s", one.ID, two.ID, three.ID)
	}
	if got := m.find(local); got != three.ID {
		t.Errorf("without a remote this machine must remember: %q", got)
	}
	raw, _ := os.ReadFile(filepath.Join(three.Dir, ProjectFile))
	if strings.Contains(string(raw), m.home) || strings.Contains(string(raw), "c/tool") {
		t.Errorf("a path entered the shared file: %s", raw)
	}
}

func TestCandidateCreatesNothing(t *testing.T) {
	m := newMachine(t)
	root := m.repo("new", "https://github.com/me/new")
	p, ok := Candidate(m.brain, root)
	if !ok || p.ID != "new" {
		t.Fatalf("%+v %v", p, ok)
	}
	if entries, _ := os.ReadDir(filepath.Join(m.brain, ProjectsDir)); len(entries) != 0 {
		t.Error("folder created early")
	}
	// The first note came before the identity file: the same folder is used.
	os.MkdirAll(filepath.Join(p.Dir, "facts"), 0o755)
	if q, created, _ := Ensure(m.brain, root, ""); !created || q.ID != p.ID {
		t.Errorf("%+v %v", q, created)
	}
	for _, dir := range []string{m.home, filepath.Join(m.home, "tmp"), m.brain} {
		if _, ok := Candidate(m.brain, dir); ok {
			t.Errorf("%s is not a project", dir)
		}
	}
	m.git(m.home, "init", "-q") // a dotfiles repository
	os.MkdirAll(filepath.Join(m.home, "plain"), 0o755)
	if _, ok := Candidate(m.brain, filepath.Join(m.home, "plain")); ok {
		t.Error("the home directory became a project")
	}
}

func TestLinkIsNeverForced(t *testing.T) {
	m := newMachine(t)
	root := m.repo("app", "https://github.com/me/app")
	m.known("app", "github.com/me/app")
	p, _ := Find(m.brain, root, "")
	link := filepath.Join(root, ".memory")
	if err := Link(p, link); err != nil || !SameDir(link, p.Dir) || LinkState(p, link) != "link" {
		t.Fatalf("link: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if !strings.Contains(string(raw), "\n/.memory\n") {
		t.Errorf("exclude: %q", raw)
	}
	if out, _ := exec.Command("git", "-C", root, "status", "--porcelain").Output(); len(out) != 0 {
		t.Errorf("project sees the link: %s", out)
	}
	if Link(p, link) == nil {
		t.Error("existing link replaced")
	}
	if runtime.GOOS == "windows" {
		if got := Physical(filepath.Join(link, "facts")); !strings.HasPrefix(got, p.Dir) {
			t.Errorf("Physical through a junction = %s", got)
		}
	}
	dir := filepath.Join(m.repo("app2", ""), ".memory")
	os.MkdirAll(dir, 0o755)
	if Link(p, dir) == nil || LinkState(p, dir) != "directory" {
		t.Error("real folder replaced")
	}
}
