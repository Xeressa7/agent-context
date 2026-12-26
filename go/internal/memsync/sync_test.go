package memsync

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Every repository lives in a temp dir with a temp home; the only remotes are
// local bare repositories.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "memsync-home-")
	if err != nil {
		panic(err)
	}
	cfg := filepath.Join(home, "gitconfig")
	os.WriteFile(cfg, []byte("[init]\n\tdefaultBranch = master\n"), 0o600)
	for k, v := range map[string]string{"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": home,
		"GIT_CONFIG_GLOBAL": cfg, "GIT_CONFIG_NOSYSTEM": "1"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

type machine struct {
	*Repo
	t *testing.T
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

var testSecret = regexp.MustCompile(`SECRET-[a-z0-9]+`)

func testScan(data []byte) (out []Finding) {
	for _, m := range testSecret.FindAll(data, -1) {
		out = append(out, Finding{Rule: "test", Value: string(m)})
	}
	return out
}

var seeded string // the first world's remote, copied by the others

// world returns one machine per name, all cloned from the same seeded remote.
func world(t *testing.T, names ...string) []*machine {
	t.Helper()
	root := t.TempDir()
	bare, seed := filepath.Join(root, "remote.git"), filepath.Join(root, "seed")
	if seeded != "" {
		if err := os.CopyFS(bare, os.DirFS(seeded)); err != nil {
			t.Fatal(err)
		}
		return clones(t, root, bare, names)
	}
	git(t, root, "init", "-q", "--bare", bare)
	git(t, root, "clone", "-q", bare, seed)
	first := &machine{&Repo{Dir: seed}, t}
	first.write("ctx.yaml", "kind: personal\n")
	first.write("profil/Ben.md", "ben\n")
	for _, p := range []string{"app", "web"} {
		first.write("projects/"+p+"/project.yaml", "name: "+p+"\n")
		first.write("projects/"+p+"/sessions/CURRENT.md", "durum\n")
		for i := range 5 {
			first.write(fmt.Sprintf("projects/%s/facts/n%d.md", p, i), fmt.Sprintf("%s not %d\nbir\niki\nuc\ndort\n", p, i))
		}
	}
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-q", "-m", "seed")
	git(t, seed, "push", "-q", "origin", "HEAD:refs/heads/master")
	seeded = filepath.Join(os.Getenv("HOME"), "seeded.git")
	if err := os.CopyFS(seeded, os.DirFS(bare)); err != nil {
		t.Fatal(err)
	}
	return clones(t, root, bare, names)
}

func clones(t *testing.T, root, bare string, names []string) []*machine {
	var out []*machine
	for _, name := range names {
		dir := filepath.Join(root, name)
		git(t, root, "clone", "-q", bare, dir)
		r := Open(dir, testScan)
		r.Host = name
		out = append(out, &machine{r, t})
	}
	return out
}

func (m *machine) write(p, text string) {
	m.t.Helper()
	os.MkdirAll(filepath.Dir(m.path(p)), 0o755)
	if err := os.WriteFile(m.path(p), []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) read(p string) string {
	raw, err := os.ReadFile(m.path(p))
	if err != nil {
		return "<missing>"
	}
	return string(raw)
}

func (m *machine) remove(p string) { os.RemoveAll(m.path(p)) }

func (m *machine) pull() State {
	m.t.Helper()
	m.sending = false
	s, err := m.Pull()
	if err != nil {
		m.t.Fatalf("%s: pull: %v", m.Host, err)
	}
	return s
}

func (m *machine) send() State {
	m.t.Helper()
	s, err := m.Send()
	if err != nil {
		m.t.Fatalf("%s: send: %v", m.Host, err)
	}
	return s
}

// files lists the working tree without git's folder.
func (m *machine) files() map[string]string {
	out := map[string]string{}
	filepath.WalkDir(m.Dir, func(p string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(m.Dir, p)
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		} else if !d.IsDir() {
			out[filepath.ToSlash(rel)] = m.read(filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func (m *machine) copies() (out []string) {
	for p, text := range m.files() {
		if strings.Contains(text, "<<<<<<<") || strings.Contains(text, ">>>>>>>") {
			m.t.Errorf("%s: conflict markers in %s", m.Host, p)
		}
		if CopyOf(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

func assertSame(t *testing.T, a, b *machine) {
	t.Helper()
	x, y := a.files(), b.files()
	for p := range x {
		if x[p] != y[p] {
			t.Errorf("%s and %s differ in %s:\n%q\n%q", a.Host, b.Host, p, x[p], y[p])
		}
	}
	if len(x) != len(y) {
		t.Errorf("%s has %d files, %s has %d", a.Host, len(x), b.Host, len(y))
	}
}

func TestNotesTravel(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	a.write("projects/app/facts/yeni not.md", "x\r\ny\r\n")
	a.write("projects/app/facts/n0.md", "app not 0\nbir\nuc\ndort\n") // a deleted line
	a.write("projects/app/sessions/.pending/ham.md", "ham\n")
	b.write("projects/web/facts/n1.md", "degisti\n")
	b.remove("projects/web/facts/n2.md")
	a.send()
	b.send()
	a.pull()
	if a.read("projects/web/facts/n1.md") != "degisti\n" || a.read("projects/web/facts/n2.md") != "<missing>" ||
		b.read("projects/app/facts/yeni not.md") != "x\ny\n" || b.read("projects/app/facts/n0.md") != "app not 0\nbir\nuc\ndort\n" {
		t.Error("a change did not arrive")
	}
	if b.read("projects/app/sessions/.pending/ham.md") != "<missing>" {
		t.Error("a raw digest was sent")
	}
	if s := a.State(); s.Problem != "" || !s.Waiting.IsZero() || len(a.copies()) != 0 {
		t.Errorf("state %+v", s)
	}
}

func TestSendWithoutChangesStaysOffline(t *testing.T) {
	a := world(t, "a")[0]
	git(t, a.Dir, "remote", "set-url", "origin", filepath.Join(a.Dir, "yok"))
	if s := a.send(); s.Offline || !s.Tried.IsZero() {
		t.Errorf("went to the network: %+v", s)
	}
	a.write("facts/x.md", "x\n")
	if s := a.send(); !s.Offline || s.Waiting.IsZero() || s.Problem != "" {
		t.Errorf("offline: %+v", s)
	}
	if s := a.pull(); !s.Offline || a.read("facts/x.md") != "x\n" {
		t.Errorf("offline pull: %+v", s)
	}
}

func TestConflicts(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	note, log := "projects/app/facts/n0.md", "projects/app/sessions/capture-log.jsonl"
	a.write(note, "a surumu\nbir\niki\nuc\ndort\n")
	b.write(note, "b surumu\nbir\niki\nuc\ndort\nb eki\n")
	a.write(log, "a satiri\n")
	b.write(log, "b satiri\n")
	a.write("profil/Kurallar.md", "a kurali\n")
	b.write("profil/Kurallar.md", "b kurali\n")
	a.remove("projects/app/facts/n1.md")
	b.write("projects/app/facts/n1.md", "silinirken degisti\n")
	a.write("projects/app/facts/n2.md", "degisirken silindi\n")
	b.remove("projects/app/facts/n2.md")
	a.send()
	b.send()
	a.pull()
	assertSame(t, a, b)
	copies := b.copies()
	if len(copies) != 1 || CopyOf(copies[0]) != note || strings.HasSuffix(copies[0], ".md") {
		t.Fatalf("copies = %v", copies)
	}
	if !strings.HasPrefix(b.read(note), "b surumu") || b.read(copies[0]) != "a surumu\nbir\niki\nuc\ndort\n" {
		t.Error("the local version must stay, the other one must be complete")
	}
	if got := b.read(log); !strings.Contains(got, "a satiri") || !strings.Contains(got, "b satiri") {
		t.Errorf("log = %q", got)
	}
	if got := b.read("profil/Kurallar.md"); !strings.Contains(got, "a kurali") || !strings.Contains(got, "b kurali") {
		t.Errorf("rules = %q", got)
	}
	if b.read("projects/app/facts/n1.md") != "silinirken degisti\n" || b.read("projects/app/facts/n2.md") != "degisirken silindi\n" {
		t.Error("a deletion won over a change")
	}
	a.remove(copies[0]) // reconciled
	a.send()
	b.pull()
	if len(b.copies()) != 0 {
		t.Error("the reconciled copy came back")
	}
}

// Another session writes to the file the merge wants to change.
func TestMergeNeverOverwritesAnEdit(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	note := "projects/app/facts/n0.md"
	a.write(note, "a surumu\n")
	a.send()
	b.step = func(at string) {
		if at == "fetched" {
			b.write(note, "yarida duzenleme\n")
		}
	}
	b.sending = false
	if _, err := b.Pull(); !errors.Is(err, ErrInUse) {
		t.Errorf("the merge should have been refused: %v", err)
	}
	b.step = nil
	if b.read(note) != "yarida duzenleme\n" || b.blocked() != "" {
		t.Errorf("edit = %q, state %q", b.read(note), b.blocked())
	}
	b.send()
	if copies := b.copies(); b.read(note) != "yarida duzenleme\n" || len(copies) != 1 || b.read(copies[0]) != "a surumu\n" {
		t.Errorf("next run: %q %v", b.read(note), copies)
	}
}

func TestHeldFileBlockingTheMergeIsNamed(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	note := "projects/app/facts/n0.md"
	b.write("projects/app/facts/baska.md", "SECRET-bir\n")
	b.write(note, "SECRET-iki\n")
	a.write(note, "a surumu\n")
	a.send()
	b.sending = false
	if s, err := b.Pull(); !errors.Is(err, ErrInUse) || !strings.Contains(s.Problem, note) || b.State().Problem != s.Problem {
		t.Errorf("%+v %v", s, err)
	}
}

func TestPushRaceIsRetried(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	b.write("facts/b.md", "b\n")
	raced := false
	b.step = func(at string) {
		if at == "merged" && !raced {
			raced = true
			a.write("facts/a.md", "a\n")
			a.send()
		}
	}
	if s := b.send(); !raced || !s.Waiting.IsZero() || b.read("facts/a.md") != "a\n" {
		t.Errorf("%+v", s)
	}
}

func TestWipedMemoryComesBack(t *testing.T) {
	for name, tc := range map[string]struct {
		wipe     func(*machine)
		root     string
		restored int
	}{
		"whole project": {func(a *machine) { a.remove("projects/app") }, "projects/app/", 7},
		"files rewritten meanwhile": {func(a *machine) {
			a.remove("projects/app")
			a.write("projects/app/sessions/CURRENT.md", "yeni oturum\n")
			a.write("projects/app/facts/ilk.md", "ilk\n")
		}, "projects/app/", 6},
		"personal notes": {func(a *machine) { a.remove("profil") }, "", 1},
		"moved elsewhere": {func(a *machine) {
			os.Rename(a.path("projects/app"), a.path("projects/uygulama"))
		}, "projects/app/", 0},
		"moved with git": {func(a *machine) {
			git(a.t, a.Dir, "mv", "projects/app", "projects/uygulama")
		}, "projects/app/", 0},
		"ordinary tidying": {func(a *machine) {
			a.remove("projects/app/facts/n0.md")
			a.remove("projects/app/facts/n1.md")
		}, "projects/app/", 0},
	} {
		t.Run(name, func(t *testing.T) {
			m := world(t, "a", "b")
			a, b := m[0], m[1]
			before := a.files()
			tc.wipe(a)
			after := a.files()
			a.write("projects/web/facts/n0.md", "baska is\n")
			a.send()
			b.pull()
			if got := a.TakeRestored(tc.root); got != tc.restored || a.TakeRestored(tc.root) != 0 {
				t.Errorf("restored %d, want %d", got, tc.restored)
			}
			for p, text := range before {
				_, survived := after[p]
				if want := survived || tc.restored > 0; (b.read(p) != "<missing>") != want || (a.read(p) != "<missing>") != want {
					t.Errorf("%s: a=%q b=%q", p, a.read(p), b.read(p))
				} else if !survived && want && a.read(p) != text {
					t.Errorf("%s came back as %q", p, a.read(p))
				}
			}
			if b.read("projects/web/facts/n0.md") != "baska is\n" {
				t.Error("the rest must still travel")
			}
		})
	}
}

func TestRemoveIsExplicit(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	if err := a.Remove("app"); err != nil {
		t.Fatal(err)
	}
	a.send()
	b.pull()
	if b.read("projects/app/project.yaml") != "<missing>" || b.read("projects/web/project.yaml") == "<missing>" {
		t.Error("exactly one project should be gone")
	}
}

func TestSecretsStay(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	a.write("projects/app/facts/gizli.md", "anahtar SECRET-abc\n")
	a.write("projects/app/facts/n0.md", "normal\n")
	git(t, a.Dir, "add", "-A") // staging it by hand changes nothing
	s := a.send()
	b.pull()
	if len(s.Held) != 1 || s.Held[0] != (Held{"projects/app/facts/gizli.md", "gizli bir deger iceriyor gibi (test)"}) {
		t.Errorf("held = %+v", s.Held)
	}
	if b.read("projects/app/facts/gizli.md") != "<missing>" || b.read("projects/app/facts/n0.md") != "normal\n" {
		t.Error("the secret left, or the rest did not")
	}
	a.write("projects/app/facts/gizli.md", "anahtar kasada\n")
	if s = a.send(); len(s.Held) != 0 {
		t.Errorf("still held: %+v", s.Held)
	}

	a.write("facts/elle.md", "SECRET-xyz\n")
	git(t, a.Dir, "add", "-A")
	git(t, a.Dir, "commit", "-q", "-m", "elle")
	git(t, a.Dir, "rm", "-q", "facts/elle.md")
	git(t, a.Dir, "commit", "-q", "-m", "geri")
	if s = a.send(); !strings.Contains(s.Problem, "facts/elle.md") || strings.Contains(s.Problem, "xyz") {
		t.Errorf("problem = %q", s.Problem)
	}
	if again := a.pull(); again.Problem != s.Problem {
		t.Errorf("the next session start does not say so: %+v", again)
	}
	b.pull()
	if strings.Contains(git(t, b.Dir, "log", "--format=%s"), "elle") {
		t.Error("a secret in the history was pushed")
	}
}

// A value a person accepted during an import does not hold later edits back.
func TestAcceptedValuesPass(t *testing.T) {
	m := world(t, "a", "b")
	a, b := m[0], m[1]
	a.write("projects/app/facts/n0.md", "SECRET-kabul\n")
	git(t, a.Dir, "commit", "-qam", "import")
	git(t, a.Dir, "update-ref", "refs/ctx/approved/app", "HEAD")
	a.write("projects/app/facts/n0.md", "SECRET-kabul\nyeni satir\n")
	if s := a.send(); s.Problem != "" || len(s.Held) != 0 {
		t.Errorf("%+v", s)
	}
	b.pull()
	if b.read("projects/app/facts/n0.md") != "SECRET-kabul\nyeni satir\n" {
		t.Error("did not arrive")
	}
}

func TestHumanStatesAreLeftAlone(t *testing.T) {
	for name, prepare := range map[string]func(*machine){
		"yarim kalmis": func(a *machine) {
			git(t, a.Dir, "checkout", "-q", "-b", "yan", "HEAD")
			a.write("facts/x.md", "yan\n")
			git(t, a.Dir, "add", "-A")
			git(t, a.Dir, "commit", "-q", "-m", "yan")
			git(t, a.Dir, "checkout", "-q", "master")
			git(t, a.Dir, "merge", "-q", "--no-ff", "--no-commit", "yan")
		},
		"baska bir dalda": func(a *machine) { git(t, a.Dir, "checkout", "-q", "-b", "deneme") },
	} {
		a := world(t, "a")[0]
		prepare(a)
		a.write("facts/y.md", "y\n")
		before := git(t, a.Dir, "status", "--porcelain") + git(t, a.Dir, "rev-parse", "HEAD")
		if s := a.send(); !strings.Contains(s.Problem, name) {
			t.Errorf("problem = %q, want %q", s.Problem, name)
		}
		if after := git(t, a.Dir, "status", "--porcelain") + git(t, a.Dir, "rev-parse", "HEAD"); after != before {
			t.Errorf("%s: touched:\n%s\n%s", name, before, after)
		}
	}
}

func TestNetworkFailures(t *testing.T) {
	a := world(t, "a")[0]
	git(t, a.Dir, "remote", "set-url", "origin", "ssh://git@h.invalid/x/y.git")
	t.Setenv("GIT_SSH_COMMAND", `echo "git@h: Permission denied (publickey)." >&2; exit 255; #`)
	if s := a.pull(); !strings.Contains(s.Problem, "giris") {
		t.Errorf("refused login: %+v", s)
	}
	// The sleeper outlives the stopped git; Windows keeps its folder busy until then.
	t.Setenv("GIT_SSH_COMMAND", "cd /; sleep 9; #")
	t.Cleanup(func() {
		for end := time.Now().Add(15 * time.Second); os.RemoveAll(a.Dir) != nil && time.Now().Before(end); {
			time.Sleep(200 * time.Millisecond)
		}
	})
	start := time.Now()
	if s := a.pull(); !s.Offline || s.Problem != "" || time.Since(start) > 9*time.Second {
		t.Errorf("hanging remote: %+v after %s", s, time.Since(start))
	}
}

func TestStaleGitLockIsRemoved(t *testing.T) {
	a := world(t, "a")[0]
	lock := filepath.Join(a.Dir, ".git", "index.lock")
	os.WriteFile(lock, nil, 0o600)
	a.write("facts/x.md", "x\n")
	if _, err := a.Send(); err == nil {
		t.Error("a fresh lock belongs to somebody")
	}
	old := time.Now().Add(-2 * staleLock)
	os.Chtimes(lock, old, old)
	os.WriteFile(a.file("index.lock"), nil, 0o600)
	if s := a.send(); !s.Waiting.IsZero() || exists(a.file("index.lock")) {
		t.Errorf("%+v", s)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestOneRunAtATime(t *testing.T) {
	a := world(t, "a")[0]
	a.step = func(string) {
		if _, err := (&Repo{Dir: a.Dir, Scan: testScan}).Pull(); err != ErrBusy {
			t.Errorf("second run: %v", err)
		}
		a.step = nil
	}
	a.pull()
}

func TestPeers(t *testing.T) {
	m := world(t, "a", "b", "c")
	a, b, c := m[0], m[1], m[2]
	b.write("projects/web/facts/iki kelime.md", "x\n")
	b.write("profil/Ben.md", "yeni\n")
	b.send()
	c.write("projects/app/facts/n0.md", "x\n")
	c.send()
	a.write("projects/app/facts/n1.md", "x\n")
	a.send()
	got := map[string]string{}
	for _, p := range a.Peers() {
		if time.Since(p.Last) > time.Minute {
			t.Errorf("%s: %s", p.Host, p.Last)
		}
		got[p.Host] = strings.Join(p.Roots, " ")
	}
	if len(got) != 2 || got["b"] != " projects/web/" || got["c"] != "projects/app/" {
		t.Errorf("%q", got)
	}
}
