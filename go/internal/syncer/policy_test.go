package syncer

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func lines(n int, prefix string) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%s satiri numara %d\n\n", prefix, i)
	}
	return b.String()
}

// An agent deletes a line that arrived a minute ago, on purpose.
func TestDeletedArrivalStaysDeleted(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": lines(3, "eski")})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	b.write("facts/n.md", lines(3, "eski")+"yeni gelen uzun bir satir\n")
	converge(b, a)
	want := lines(3, "eski") + "kendi satirim\n"
	a.write("facts/n.md", want)
	converge(a, b)
	// It may also have been written from a copy older than the arrival; the
	// arrived version is kept beside it, the saved file stays as it is.
	if a.read("facts/n.md") != want || b.read("facts/n.md") != want || len(a.conflicts()) != 1 {
		t.Errorf("%q %v", a.read("facts/n.md"), a.conflicts())
	}
	edited := strings.Replace(want, "eski satiri numara 2", "degisti", 1)
	a.write("facts/n.md", edited)
	converge(a, b)
	if b.read("facts/n.md") != edited || len(a.conflicts()) != 1 {
		t.Errorf("later edits made more copies: %v", a.conflicts())
	}
}

// Somebody saves a file from a copy older than the arrival.
func TestStaleRewriteKeepsBoth(t *testing.T) {
	t.Parallel()
	old := lines(3, "eski")
	bare := newRemote(t, map[string]string{"facts/n.md": old})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	b.write("facts/n.md", strings.Replace(old, "eski satiri numara 1", "b'nin duzelttigi satir", 1))
	converge(b, a)
	mine := old + "a'nin ekledigi\n"
	a.write("facts/n.md", mine)
	converge(a, b)
	if b.read("facts/n.md") != mine {
		t.Errorf("the saved file was altered: %q", b.read("facts/n.md"))
	}
	if c := b.conflicts(); len(c) != 1 || !strings.Contains(b.read(c[0]), "b'nin duzelttigi satir") {
		t.Errorf("copies: %v", c)
	}
}

func TestAlternatingEditsMakeNoCopies(t *testing.T) {
	t.Parallel()
	p := "projects/x/sessions/CURRENT.md"
	turn := func(i int) string { return fmt.Sprintf("## Tur %d\n\n- Durum: test edildi\n- is %d bitti\n", i, i) }
	bare := newRemote(t, map[string]string{p: turn(1) + "\n" + turn(0)})
	clones := []*clone{newClone(t, bare, "a"), newClone(t, bare, "b")}
	for i := 2; i < 8; i++ {
		c := clones[i%2]
		c.sync()
		text := turn(i) + "\n" + turn(i-1)
		c.write(p, text)
		converge(clones...)
		if clones[0].read(p) != text || len(clones[0].conflicts()) != 0 {
			t.Fatalf("edit %d: %q %v", i, clones[0].read(p), clones[0].conflicts())
		}
	}
}

func TestCaseOnlyRename(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/Not.md": "bir\n", "facts/Iki.md": "iki\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	git(t, a.dir, "-c", "core.ignorecase=false", "mv", "facts/Not.md", "facts/gecici")
	git(t, a.dir, "mv", "facts/gecici", "facts/not.md")
	git(t, a.dir, "mv", "facts/Iki.md", "facts/gecici")
	git(t, a.dir, "mv", "facts/gecici", "facts/iki.md")
	a.write("facts/iki.md", "iki, duzeltildi\n")
	git(t, a.dir, "add", "-A")
	git(t, a.dir, "commit", "-qm", "case")
	a.sync()
	for i := 0; i < 2; i++ {
		if st := b.sync(); len(st.Held) != 0 {
			t.Fatalf("held: %v", st.Held)
		}
	}
	got := b.files()
	if got["facts/not.md"] != "bir\n" || got["facts/iki.md"] != "iki, duzeltildi\n" || got["facts/Not.md"] != "" || len(b.conflicts()) != 0 {
		t.Errorf("files: %v", got)
	}
	b.write("facts/not.md", "bir, duzeltildi\n")
	converge(b, a)
	assertSame(t, a, b)
	if a.read("facts/not.md") != "bir, duzeltildi\n" || strings.Contains(git(t, a.dir, "ls-files"), "facts/Not.md") {
		t.Errorf("edit after the rename: %s", git(t, a.dir, "ls-files"))
	}
}

func project(id string, notes int) map[string]string {
	root := "projects/" + id + "/"
	files := map[string]string{root + "project.yaml": "name: " + id + "\nremotes: []\n", root + "tasks/OPEN.md": "# gercek isler\n",
		root + "sessions/CURRENT.md": "# gercek durum\n"}
	for i := 0; i < notes; i++ {
		files[fmt.Sprintf("%sfacts/n%d.md", root, i)] = fmt.Sprintf("%s notu %d\n", id, i)
	}
	return files
}

func (c *clone) count(prefix string) (n int) {
	for p := range c.files() {
		if strings.HasPrefix(p, prefix) {
			n++
		}
	}
	return n
}

// `rm -rf .memory/` follows the link. The folder comes back from the last
// commit, whether or not somebody has already written the next note.
func TestWipedProjectIsRestored(t *testing.T) {
	t.Parallel()
	for name, wipe := range map[string]func(c *clone){
		"folder":          func(c *clone) { os.RemoveAll(c.path("projects/app")) },
		"then a new note": func(c *clone) { os.RemoveAll(c.path("projects/app")); c.write("projects/app/facts/yeni.md", "yeni\n") },
		"notes only":      func(c *clone) { os.RemoveAll(c.path("projects/app/facts")) },
		"committed by hand": func(c *clone) {
			os.RemoveAll(c.path("projects/app"))
			git(t, c.dir, "add", "-A")
			git(t, c.dir, "commit", "-qm", "elle")
		},
		"templates and committed": func(c *clone) {
			os.RemoveAll(c.path("projects/app"))
			c.write("projects/app/tasks/OPEN.md", "# bos sablon\n")
			git(t, c.dir, "add", "-A")
			git(t, c.dir, "commit", "-qm", "elle")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bare := newRemote(t, project("app", 30))
			a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
			settle(a, b)
			wipe(a)
			a.write("facts/baska.md", "baska\n")
			a.sync()
			b.sync()
			for _, c := range []*clone{a, b} {
				if n := c.count("projects/app/facts/n"); n != 30 {
					t.Errorf("%s: %d notes left", c.name, n)
				}
				if name != "templates and committed" && c.read("projects/app/tasks/OPEN.md") != "# gercek isler\n" {
					t.Errorf("%s: %q", c.name, c.read("projects/app/tasks/OPEN.md"))
				}
			}
			if name == "then a new note" && b.read("projects/app/facts/yeni.md") != "yeni\n" {
				t.Error("the new note was lost")
			}
			if b.read("facts/baska.md") != "baska\n" {
				t.Error("the rest did not sync")
			}
			if TakeRestored(a.dir, "projects/app/") == 0 || TakeRestored(a.dir, "projects/app/") != 0 {
				t.Error("must be told exactly once")
			}
		})
	}
}

func TestHooksSeeAWipeWithoutGit(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, project("app", 6))
	a := newClone(t, bare, "a")
	a.sync()
	if LooksWiped(a.dir) {
		t.Fatal("healthy memory looks wiped")
	}
	os.RemoveAll(a.path("projects/app"))
	if !LooksWiped(a.dir) {
		t.Fatal("not noticed")
	}
	if err := Repair(a.options()); err != nil || LooksWiped(a.dir) || a.count("projects/app/") != 9 {
		t.Errorf("%v %d", err, a.count("projects/app/"))
	}
}

// Deleting many notes is ordinary work, and so is moving them.
func TestOrdinaryDeletionsSync(t *testing.T) {
	t.Parallel()
	files := project("app", 20)
	for p, text := range project("kucuk", 3) {
		files[p] = text
	}
	bare := newRemote(t, files)
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	settle(a, b)
	for i := 0; i < 20; i++ { // condensed into one
		os.Remove(a.path(fmt.Sprintf("projects/app/facts/n%d.md", i)))
	}
	a.write("projects/app/facts/ozet.md", "ozet\n")
	for i := 0; i < 3; i++ {
		os.Remove(a.path(fmt.Sprintf("projects/kucuk/facts/n%d.md", i)))
	}
	converge(a, b)
	if b.count("projects/app/facts/") != 1 || b.count("projects/kucuk/facts/") != 0 {
		t.Errorf("deletions did not travel: %d %d", b.count("projects/app/facts/"), b.count("projects/kucuk/facts/"))
	}
	if err := os.Rename(a.path("projects/app"), a.path("projects/uyg")); err != nil {
		t.Fatal(err)
	}
	converge(a, b)
	if b.count("projects/app/") != 0 || b.count("projects/uyg/") != 4 {
		t.Errorf("a renamed folder came back: %d %d", b.count("projects/app/"), b.count("projects/uyg/"))
	}
}

func TestProjectRemovedOnPurpose(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, project("app", 12))
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	settle(a, b)
	a.write("facts/elle.md", "elle\n")
	git(t, a.dir, "add", "-A")
	git(t, a.dir, "commit", "-qm", "elle") // a manual commit in the same push
	o := a.options()
	o.Remove = "app"
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	converge(b, a)
	if a.count("projects/app/") != 0 || b.count("projects/app/") != 0 || b.read("facts/elle.md") != "elle\n" {
		t.Errorf("a=%d b=%d", a.count("projects/app/"), b.count("projects/app/"))
	}
}

// A file could not be updated yet; somebody commits the outdated copy by hand.
func TestManualCommitCannotRevertAnArrival(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{"outdated copy": "", "with an edit of its own": "b'nin kendi satiri burada\n"} {
		for _, push := range []bool{false, true} {
			t.Run(fmt.Sprint(name, push), func(t *testing.T) {
				t.Parallel()
				old := lines(6, "eski")
				bare := newRemote(t, map[string]string{"kilit/k.md": old})
				a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
				settle(a, b)
				a.write("kilit/k.md", strings.Replace(old, "eski satiri numara 0", "a'nin yeni bilgisi", 1))
				a.sync()
				release := b.block("kilit/k.md")
				b.sync()
				release()
				if !strings.HasPrefix(b.read("kilit/k.md"), "eski satiri numara 0") {
					t.Fatal("the file was updated after all; the test proves nothing")
				}
				if edit != "" {
					b.write("kilit/k.md", b.read("kilit/k.md")+edit)
				}
				b.write("facts/x.md", "x\n")
				git(t, b.dir, "add", "-A")
				git(t, b.dir, "commit", "-qm", "elle")
				if push {
					git(t, b.dir, "push", "-q", "origin", "HEAD:master")
				}
				converge(b, a)
				for _, c := range []*clone{a, b} {
					if got := c.read("kilit/k.md"); !strings.Contains(got, "a'nin yeni bilgisi") || !strings.Contains(got, edit) || len(c.conflicts()) != 0 {
						t.Errorf("%s: %q %v", c.name, got, c.conflicts())
					}
				}
			})
		}
	}
}

// block makes a file impossible to replace on this platform.
func (c *clone) block(p string) (release func()) {
	target, mode := c.path(p), os.FileMode(0o644)
	if runtime.GOOS != "windows" {
		target, mode = filepath.Dir(target), 0o755
		if os.Getuid() == 0 {
			c.t.Skip("root writes anywhere")
		}
	}
	os.Chmod(target, 0o555)
	return func() { os.Chmod(target, mode) }
}

// What was accepted once does not hold a file again; a new value does.
func TestOnlyNewFindingsHold(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "SECRET-eski kabul edildi\n", "projects/p/sessions/capture-log.jsonl": "SECRET-eski\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	keep := t.TempDir()
	run := func() Status {
		o := a.options()
		o.KeepDir = keep
		st, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	a.write("facts/n.md", a.read("facts/n.md")+"masum satir\n")
	a.write("projects/p/sessions/capture-log.jsonl", "SECRET-eski\nyeni kayit\n")
	if st := run(); len(st.Held) != 0 {
		t.Fatalf("held for an old finding: %v", st.Held)
	}
	text := a.read("facts/n.md") + "SECRET-yeni\n"
	a.write("facts/n.md", text)
	if st := run(); len(st.Held) != 1 {
		t.Fatalf("new finding passed: %v", st.Held)
	}
	b.sync()
	if strings.Contains(b.read("facts/n.md"), "SECRET-yeni") || !strings.Contains(b.read("facts/n.md"), "masum") {
		t.Errorf("b: %q", b.read("facts/n.md"))
	}
	kept, _ := os.ReadDir(keep)
	if len(kept) != 1 {
		t.Fatalf("kept copies: %v", kept)
	}
	if raw, _ := os.ReadFile(filepath.Join(keep, kept[0].Name())); string(raw) != text {
		t.Errorf("kept copy: %q", raw)
	}
	a.write("facts/n.md", "temiz\n")
	run()
	a.now = func() time.Time { return time.Now().Add(keptFor + time.Hour) }
	run()
	if kept, _ := os.ReadDir(keep); len(kept) != 0 {
		t.Error("not pruned")
	}
}

// A merge opened by hand while a sync runs: no markers travel.
func TestManualMergeDuringSync(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"blobs", "merged", "push"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			bare := newRemote(t, map[string]string{"facts/n.md": "ilk\n"})
			a, c := newClone(t, bare, "a"), newClone(t, bare, "c")
			settle(a, c)
			a.write("facts/n.md", "a surumu\n")
			a.sync()
			c.write("facts/n.md", "c surumu\n")
			c.write("facts/m.md", "m\n")
			c.step = func(name string) {
				if name == at {
					c.step = nil
					c.write("facts/n.md", "<<<<<<< HEAD\nc surumu\n=======\na surumu\n>>>>>>> origin/master\n")
					c.write(".git/MERGE_HEAD", git(t, a.dir, "rev-parse", "HEAD")+"\n")
				}
			}
			_, _ = Run(c.options())
			os.Remove(c.path(".git/MERGE_HEAD")) // even if the state file is gone
			st := c.sync()
			a.sync()
			if strings.Contains(a.all(), "<<<<<<<") {
				t.Error("markers reached the other computer")
			}
			if len(st.Held) != 1 || st.Held[0].Kind() != KindTechnical {
				t.Errorf("held: %v", st.Held)
			}
		})
	}
}

// Amend and force-push on this machine, then go on working.
func TestOwnRewriteDoesNotWedge(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a := newClone(t, bare, "a")
	a.write("facts/x.md", "x\n")
	a.sync()
	git(t, a.dir, "commit", "-q", "--amend", "-m", "temiz")
	git(t, a.dir, "push", "-q", "--force", "origin", "HEAD:master")
	a.write("facts/y.md", "y\n")
	if st := a.sync(); st.Unpushed != 0 {
		t.Errorf("%+v", st)
	}
}

func TestRewrittenRemoteStops(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("facts/sizan.md", "sizan bilgi\n")
	converge(a, b)
	git(t, b.dir, "reset", "-q", "--hard", "HEAD~1")
	git(t, b.dir, "push", "-q", "--force", "origin", "HEAD:master")
	purged := git(t, bare, "rev-parse", "master")
	a.write("facts/yeni.md", "yeni\n")
	git(t, a.dir, "fetch", "-q") // somebody looks around by hand
	for i := 0; i < 2; i++ {
		st, err := Run(a.options())
		if err == nil || st.Kind != KindHistory || !st.NeedsAttention(time.Now()) {
			t.Fatalf("%+v %v", st, err)
		}
	}
	if git(t, bare, "rev-parse", "master") != purged {
		t.Error("purged history was pushed back")
	}
	if a.read("facts/yeni.md") != "yeni\n" || a.read("facts/sizan.md") != "sizan bilgi\n" {
		t.Error("local files touched")
	}
}

func TestBranchIsPinned(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a := newClone(t, bare, "a")
	a.sync()
	for _, args := range [][]string{{"checkout", "-q", "-b", "deneme"}, {"checkout", "-q", "--detach"}} {
		git(t, a.dir, args...)
		a.write("facts/x.md", "x\n")
		if st, err := Run(a.options()); err == nil || st.Kind != KindBranch {
			t.Errorf("%v: %+v %v", args, st, err)
		}
	}
	if strings.Contains(git(t, bare, "for-each-ref"), "deneme") {
		t.Error("another branch was pushed")
	}
	git(t, a.dir, "checkout", "-q", "master")
	a.sync()
}

func TestSubmoduleEntryIsIgnored(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	git(t, a.dir, "update-index", "--add", "--cacheinfo", "160000,"+git(t, a.dir, "rev-parse", "HEAD")+",alt")
	git(t, a.dir, "commit", "-qm", "link")
	a.write("facts/a.md", "a\n")
	converge(a, b)
	b.write("facts/b.md", "b\n")
	converge(b, a)
	if !strings.Contains(git(t, b.dir, "ls-tree", "HEAD"), "160000") || a.read("facts/b.md") != "b\n" {
		t.Errorf("%s", git(t, b.dir, "ls-tree", "HEAD"))
	}
}

func TestUnwritableFileIsReported(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n", "kilit/k.md": "k\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	b.write("kilit/k.md", "yeni\n")
	b.write("facts/n.md", "yeni\n")
	b.sync()
	release := a.block("kilit/k.md")
	st := a.sync()
	release()
	if len(st.Held) != 1 || st.Held[0].Path != "kilit/k.md" || st.Held[0].Kind() != KindTechnical || a.read("facts/n.md") != "yeni\n" {
		t.Errorf("held = %v", st.Held)
	}
	converge(a, b)
	assertSame(t, a, b)
	if a.read("kilit/k.md") != "yeni\n" {
		t.Error("not caught up")
	}
}

func TestLongPaths(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	long := "facts/" + strings.Repeat("uzun-klasor-adi/", 14) + "not.md"
	for i := 0; i < 2; i++ {
		a.write(long, fmt.Sprintf("surum %d\n", i))
		converge(a, b)
		if got := b.read(long); got != fmt.Sprintf("surum %d\n", i) {
			t.Fatalf("%q", got)
		}
	}
	os.Remove(a.path(long))
	converge(a, b)
	if _, err := os.Stat(b.path(long)); err == nil {
		t.Error("deletion did not arrive")
	}
}

func TestAuthIsNotOffline(t *testing.T) {
	for text, auth := range map[string]bool{
		"fatal: Authentication failed for 'https://github.com/x/y.git/'":                                true,
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled":            true,
		"git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.": true,
		"remote: Permission to x/y.git denied to z.":                                                    true,
		"fatal: unable to access 'https://github.com/x/y/': The requested URL returned error: 403":      true,
		"fatal: unable to access 'https://github.com/x/y/': Could not resolve host: github.com":         false,
		"ssh: connect to host github.com port 22: Connection timed out":                                 false,
	} {
		if got := authFailure(&gitError{text: text}); got != auth {
			t.Errorf("%v: %s", got, text)
		}
	}
	now := time.Now()
	for i, tc := range []struct {
		s    Status
		want bool
	}{
		{Status{Offline: true, FailingSince: now.Add(-48 * time.Hour)}, false}, // nothing waits
		{Status{Offline: true, FailingSince: now.Add(-48 * time.Hour), Unpushed: 2}, true},
		{Status{Offline: true, FailingSince: now.Add(-time.Hour), Unpushed: 2}, false},
		{Status{Problem: "x", Kind: KindAuth, FailingSince: now}, true},
		{Status{Problem: "x", Kind: KindOther, FailingSince: now}, false},
		{Status{LastOK: now}, false},
	} {
		if tc.s.NeedsAttention(now) != tc.want {
			t.Errorf("case %d", i)
		}
	}
}
