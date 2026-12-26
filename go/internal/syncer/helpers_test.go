package syncer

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
	home, err := os.MkdirTemp("", "syncer-home-")
	if err != nil {
		panic(err)
	}
	cfg := filepath.Join(home, "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = Test\n\temail = test@example.invalid\n[init]\n\tdefaultBranch = master\n"), 0o600)
	for k, v := range map[string]string{"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": home,
		"GIT_CONFIG_GLOBAL": cfg, "GIT_CONFIG_NOSYSTEM": "1"} {
		os.Setenv(k, v)
	}
	settleTime = 30 * time.Millisecond
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

type clone struct {
	t    *testing.T
	dir  string
	name string
	step func(string)
	now  func() time.Time
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRemote returns a bare repository seeded with one commit.
func newRemote(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "remote.git")
	git(t, root, "init", "-q", "--bare", bare)
	seed := filepath.Join(root, "seed")
	git(t, root, "clone", "-q", bare, seed)
	c := &clone{t: t, dir: seed}
	c.write("ctx.yaml", "kind: personal\n")
	for p, text := range files {
		c.write(p, text)
	}
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-q", "-m", "seed")
	git(t, seed, "push", "-q", "origin", "HEAD:refs/heads/master")
	return bare
}

func newClone(t *testing.T, bare, name string) *clone {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	git(t, filepath.Dir(dir), "clone", "-q", bare, dir)
	return &clone{t: t, dir: dir, name: name}
}

func (c *clone) path(p string) string { return filepath.Join(c.dir, filepath.FromSlash(p)) }

func (c *clone) write(p, text string) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Dir(c.path(p)), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(c.path(p), []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func (c *clone) read(p string) string {
	raw, err := os.ReadFile(c.path(p))
	if err != nil {
		return "<" + p + " missing>"
	}
	return string(raw)
}

var testSecret = regexp.MustCompile(`SECRET-[a-z0-9]+`)

func testScan(_ string, data []byte) []Reason {
	var out []Reason
	for _, m := range testSecret.FindAll(data, -1) {
		out = append(out, Reason{Kind: KindSecret, Text: "test", Value: string(m)})
	}
	return out
}

func (c *clone) options() Options {
	return Options{Dir: c.dir, Scan: testScan, host: c.name, step: c.step, now: c.now, Wait: 5 * time.Second}
}

func (c *clone) sync() Status {
	c.t.Helper()
	s, err := Run(c.options())
	if err != nil {
		c.t.Fatalf("%s: sync: %v", c.name, err)
	}
	return s
}

type crashed struct{ at string }

// syncCrash runs a sync that dies at the n-th occurrence of a step. No cleanup
// code of the program runs after that point except closing the lock.
func (c *clone) syncCrash(at string, n int) (died bool) {
	opts := c.options()
	seen := 0
	opts.step = func(name string) {
		if name == at || at == "*" {
			if seen++; seen == n {
				panic(crashed{name})
			}
		}
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(crashed); !ok {
				panic(r)
			}
			died = true
		}
	}()
	if _, err := Run(opts); err != nil && !errors.Is(err, ErrBusy) {
		c.t.Fatalf("%s: %v", c.name, err)
	}
	return false
}

// files lists the working tree without git's folder.
func (c *clone) files() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(c.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(c.dir, p)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		raw, _ := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(raw)
		return nil
	})
	return out
}

func (c *clone) all() string {
	var b strings.Builder
	for p, text := range c.files() {
		fmt.Fprintf(&b, "== %s\n%s\n", p, text)
	}
	return b.String()
}

func (c *clone) conflicts() []string {
	var out []string
	for p := range c.files() {
		if isConflictCopy(p) {
			out = append(out, p)
		}
	}
	return out
}

func assertSame(t *testing.T, clones ...*clone) {
	t.Helper()
	want := clones[0].files()
	for _, c := range clones[1:] {
		got := c.files()
		for p, text := range want {
			if other, ok := got[p]; !ok || other != text {
				t.Errorf("%s and %s differ in %s:\n%q\n%q", clones[0].name, c.name, p, text, got[p])
			}
		}
		for p := range got {
			if _, ok := want[p]; !ok {
				t.Errorf("%s has extra %s", c.name, p)
			}
		}
	}
}

func assertNoMarkers(t *testing.T, c *clone) {
	t.Helper()
	for p, text := range c.files() {
		if strings.Contains(text, "<<<<<<<") || strings.Contains(text, ">>>>>>>") {
			t.Errorf("%s: conflict markers in %s", c.name, p)
		}
	}
}

func settle(clones ...*clone) {
	for i := 0; i < 2; i++ {
		for _, c := range clones {
			c.sync()
		}
	}
}

// converge syncs in turn until every clone is at the same commit and at rest.
func converge(clones ...*clone) {
	clones[0].t.Helper()
	for i := 0; i < 5; i++ {
		heads := map[string]bool{}
		idle := true
		for _, c := range clones {
			c.sync()
			var bases map[string]base
			readJSON(filepath.Join(c.dir, ".git", workDirName, "bases.json"), &bases)
			idle = idle && len(bases) == 0
		}
		for _, c := range clones {
			heads[(&repo{dir: c.dir, gitDir: filepath.Join(c.dir, ".git")}).ref("refs/heads/master")] = true
		}
		if len(heads) == 1 && idle {
			return
		}
	}
	clones[0].t.Error("clones did not converge")
}

func note(title, body string) string {
	return "---\ntitle: " + title + "\nupdated: 2026-12-26\n---\n\n" + body
}
