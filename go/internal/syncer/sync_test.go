package syncer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChangesTravelBothWays(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/old.md": note("Old", "x\n"), "facts/gone.md": "bye\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("facts/çalışma notu.md", note("Yeni", "satır\n"))
	os.Remove(a.path("facts/gone.md"))
	if err := os.Rename(a.path("facts/old.md"), a.path("facts/new.md")); err != nil {
		t.Fatal(err)
	}
	b.write("projects/p/facts/n.md", "p\n")
	converge(a, b)
	assertSame(t, a, b)
	if !strings.Contains(b.read("facts/çalışma notu.md"), "satır") || !strings.Contains(a.read("projects/p/facts/n.md"), "p") {
		t.Error("note did not travel")
	}
	if _, err := os.Stat(b.path("facts/gone.md")); err == nil {
		t.Error("deletion did not travel")
	}
	if got := git(t, b.dir, "log", "--format=%s", "-20"); !strings.Contains(got, "sync: a ") {
		t.Errorf("subject prefix: %s", got)
	}
	arrived, last := Arrivals(b.dir, 0)
	if last == 0 || len(arrived) == 0 || arrived[0].Host != "a" {
		t.Errorf("arrivals: %+v", arrived)
	}
	// Nothing left to do: no new commits, clean status.
	before := git(t, a.dir, "rev-parse", "HEAD")
	settle(a, b)
	if git(t, a.dir, "rev-parse", "HEAD") != before || git(t, b.dir, "status", "--porcelain") != "" {
		t.Error("idle sync changed something")
	}
}

func TestConflictKeepsBothSides(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": note("N", "base line\n")})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("facts/n.md", note("N", "from a\n"))
	b.write("facts/n.md", note("N", "from b\n"))
	converge(a, b)
	assertSame(t, a, b)
	assertNoMarkers(t, a)
	all := a.all()
	if !strings.Contains(all, "from a") || !strings.Contains(all, "from b") {
		t.Errorf("a side was lost:\n%s", all)
	}
	copies := Conflicts(a.dir)
	if len(copies) != 1 || copies[0].Original != "facts/n.md" {
		t.Fatalf("conflicts = %+v", copies)
	}
	// No echo: more runs change nothing.
	head := git(t, a.dir, "rev-parse", "HEAD")
	settle(a, b, a)
	if git(t, b.dir, "rev-parse", "HEAD") != head {
		t.Error("conflict echoes")
	}
	// Reconciled once, gone everywhere.
	b.write("facts/n.md", note("N", "from a\nfrom b\n"))
	os.Remove(b.path(copies[0].Copy))
	converge(b, a)
	assertSame(t, a, b)
	if len(Conflicts(a.dir)) != 0 {
		t.Error("reconciled copy came back")
	}
}

func TestDifferentLinesMergeCleanly(t *testing.T) {
	t.Parallel()
	body := "one\n\ntwo\n\nthree\n\nfour\n\nfive\n"
	bare := newRemote(t, map[string]string{"facts/n.md": body})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("facts/n.md", strings.Replace(body, "one", "ONE", 1))
	b.write("facts/n.md", strings.Replace(body, "five", "FIVE", 1))
	converge(a, b)
	assertSame(t, a, b)
	if got := a.read("facts/n.md"); !strings.Contains(got, "ONE") || !strings.Contains(got, "FIVE") || len(a.conflicts()) != 0 {
		t.Errorf("merge: %q %v", got, a.conflicts())
	}
}

func TestAppendOnlyFilesUnion(t *testing.T) {
	t.Parallel()
	log := "projects/p/sessions/capture-log.jsonl"
	bare := newRemote(t, map[string]string{log: "{\"n\": 0}\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write(log, a.read(log)+"{\"n\": \"a\"}\n")
	b.write(log, b.read(log)+"{\"n\": \"b\"}\n")
	converge(a, b)
	assertSame(t, a, b)
	if got := a.read(log); strings.Count(got, "\n") != 3 || len(a.conflicts()) != 0 {
		t.Errorf("union: %q", got)
	}
}

func TestDeleteLosesToModify(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/x.md": "x\n", "facts/y.md": "y\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	os.Remove(a.path("facts/x.md"))
	a.write("facts/y.md", "y edited\n")
	b.write("facts/x.md", "x edited\n")
	os.Remove(b.path("facts/y.md"))
	converge(a, b)
	assertSame(t, a, b)
	if a.read("facts/x.md") != "x edited\n" || a.read("facts/y.md") != "y edited\n" {
		t.Errorf("modified version lost: %s", a.all())
	}
}

func TestFindingIsHeldWhileOthersSync(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "one\n\ntwo\n\nthree\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("facts/n.md", "one\n\ntwo\n\nthree\nSECRET-abc\n")
	a.write("facts/ok.md", "fine\n")
	b.write("facts/n.md", "ONE\n\ntwo\n\nthree\n")
	b.sync()
	st := a.sync()
	if len(st.Held) != 1 || st.Held[0].Path != "facts/n.md" {
		t.Fatalf("held = %+v", st.Held)
	}
	b.sync()
	if b.read("facts/ok.md") != "fine\n" {
		t.Error("other files must sync")
	}
	if !strings.Contains(a.read("facts/n.md"), "SECRET-abc") {
		t.Error("held file was touched")
	}
	if strings.Contains(remoteObjects(t, bare), "SECRET-") {
		t.Error("secret reached the remote")
	}
	// The value is removed: the edit merges with what arrived meanwhile.
	a.write("facts/n.md", "one\n\ntwo\n\nthree\nedited\n")
	converge(a, b)
	assertSame(t, a, b)
	if got := b.read("facts/n.md"); got != "ONE\n\ntwo\n\nthree\nedited\n" {
		t.Errorf("held edit reverted the other side: %q", got)
	}
}

func TestHeldFileRestoredTakesRemoteVersion(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "one\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("facts/n.md", "one\nSECRET-abc\n")
	b.write("facts/n.md", "changed\n")
	b.sync()
	a.sync()
	a.write("facts/n.md", "one\n") // the edit is undone
	settle(a, b)
	if a.read("facts/n.md") != "changed\n" || b.read("facts/n.md") != "changed\n" {
		t.Errorf("a=%q b=%q", a.read("facts/n.md"), b.read("facts/n.md"))
	}
}

func remoteObjects(t *testing.T, bare string) string {
	t.Helper()
	var out strings.Builder
	for _, line := range strings.Split(git(t, bare, "rev-list", "--all", "--objects"), "\n") {
		oid, _, _ := strings.Cut(line, " ")
		if git(t, bare, "cat-file", "-t", oid) == "blob" {
			out.WriteString(git(t, bare, "cat-file", "blob", oid) + "\n")
		}
	}
	return out.String()
}

func TestSecretInManualHistoryNeverPushed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		make func(c *clone)
	}{
		{"commit", func(c *clone) {
			c.write("facts/s.md", "SECRET-abc\n")
			git(t, c.dir, "add", "-A")
			git(t, c.dir, "commit", "-q", "--no-verify", "-m", "manual")
		}},
		{"removed later", func(c *clone) {
			c.write("facts/s.md", "SECRET-abc\n")
			git(t, c.dir, "add", "-A")
			git(t, c.dir, "commit", "-q", "--no-verify", "-m", "manual")
			c.write("facts/s.md", "clean\n")
			git(t, c.dir, "commit", "-q", "--no-verify", "-am", "fix")
		}},
		{"merge and rename", func(c *clone) {
			git(t, c.dir, "checkout", "-q", "-b", "side")
			c.write("facts/s.md", "SECRET-abc\n")
			git(t, c.dir, "add", "-A")
			git(t, c.dir, "commit", "-q", "--no-verify", "-m", "side")
			git(t, c.dir, "mv", "facts/s.md", "facts/moved.md")
			git(t, c.dir, "commit", "-q", "--no-verify", "-m", "rename")
			git(t, c.dir, "checkout", "-q", "master")
			git(t, c.dir, "merge", "-q", "--no-ff", "--no-verify", "-m", "merge", "side")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
			a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
			b.write("facts/b.md", "b\n")
			b.sync()
			a.write("facts/good.md", "good\n")
			tc.make(a)
			before := a.files()
			st := a.sync()
			b.sync()
			if strings.Contains(remoteObjects(t, bare), "SECRET-") {
				t.Fatal("secret reached the remote")
			}
			if b.read("facts/good.md") != "good\n" {
				t.Errorf("rest did not sync: %+v", st)
			}
			for p, text := range before {
				if p != ".gitignore" && p != ".gitattributes" && a.read(p) != text {
					t.Errorf("%s changed on disk", p)
				}
			}
		})
	}
}

// The other computer pushes between our fetch and our push.
func TestPushRace(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	races := 0
	a.step = func(name string) {
		if name == "push" && races < 3 {
			races++
			b.write("facts/b.md", strings.Repeat("b\n", races))
			b.sync()
		}
	}
	a.write("facts/a.md", "a\n")
	if st := a.sync(); st.Unpushed != 0 {
		t.Errorf("status: %+v", st)
	}
	b.sync()
	assertSame(t, a, b)
	if races != 3 {
		t.Errorf("races = %d", races)
	}
}

func TestOfflineIsSilentAndRecovers(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	if err := os.Rename(bare, bare+".off"); err != nil {
		t.Fatal(err)
	}
	a.write("facts/a.md", "a\n")
	st := a.sync()
	if !st.Offline || st.Unpushed == 0 || st.Problem != "" || !st.LastOK.IsZero() {
		t.Errorf("offline status: %+v", st)
	}
	if err := os.Rename(bare+".off", bare); err != nil {
		t.Fatal(err)
	}
	converge(a, b)
	assertSame(t, a, b)
}

func TestNeverSynced(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	for _, p := range []string{"sessions/.pending/x.md", "projects/p/sessions/.pending/y.md",
		"projects/p/x.lock", "facts/.ctx-flush-1", "x.log"} {
		a.write(p, "local\n")
	}
	a.write("projects/p/facts/real.md", "real\n")
	settle(a, b)
	for p := range b.files() {
		if strings.Contains(p, ".pending") || strings.HasSuffix(p, ".lock") || strings.HasSuffix(p, ".log") || strings.Contains(p, ".ctx-") {
			t.Errorf("%s was synced", p)
		}
	}
	if b.read("projects/p/facts/real.md") != "real\n" {
		t.Error("real note missing")
	}
}

func TestLineEndings(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/crlf.md": "a\r\nb\r\n", "facts/lf.md": "a\nb\n"})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	settle(a, b)
	if got := git(t, a.dir, "log", "--format=%s", "--", "facts"); strings.Contains(got, "sync:") {
		t.Errorf("notes were rewritten: %s", got)
	}
	a.write("facts/lf.md", "a\r\nb\r\n") // same text, other line ends
	a.write("facts/new.md", "x\r\ny\r\n")
	a.sync()
	if got := git(t, a.dir, "log", "--format=%s", "--", "facts/lf.md"); strings.Contains(got, "sync:") {
		t.Error("line ends alone made a commit")
	}
	b.write("facts/lf.md", "a\nb\nc\n")
	settle(b, a)
	if a.read("facts/lf.md") != "a\nb\nc\n" || b.read("facts/new.md") != "x\ny\n" {
		t.Errorf("a=%q b=%q", a.read("facts/lf.md"), b.read("facts/new.md"))
	}
}

func TestUnsharablePathsAreHeld(t *testing.T) {
	t.Parallel()
	if !portable("facts/çalışma notu.md") || portable("a/con.md") || portable("a/b:c.md") || portable("../x") || portable("a/.GIT/x") {
		t.Fatal("portable")
	}
	bare := newRemote(t, map[string]string{"facts/Note.md": "n\n"})
	a := newClone(t, bare, "a")
	nested := filepath.Join(a.dir, "projects", "inner")
	os.MkdirAll(nested, 0o755)
	git(t, nested, "init", "-q")
	a.write("projects/inner/x.md", "x\n")
	git(t, nested, "add", "-A")
	git(t, nested, "commit", "-q", "-m", "x")
	st := a.sync()
	if len(st.Held) != 1 || st.Held[0].Path != "projects/inner" {
		t.Errorf("held = %+v", st.Held)
	}
}

func TestStaleLocksAndOpenMerge(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a := newClone(t, bare, "a")
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{".git/index.lock", ".git/refs/heads/master.lock"} {
		a.write(p, "")
		os.Chtimes(a.path(p), old, old)
	}
	a.write("facts/a.md", "a\n")
	if st := a.sync(); st.Unpushed != 0 {
		t.Errorf("%+v", st)
	}
	a.write(".git/MERGE_HEAD", git(t, a.dir, "rev-parse", "HEAD")+"\n")
	a.write("facts/n.md", "<<<<<<< HEAD\n")
	if _, err := Run(a.options()); err == nil {
		t.Error("an open merge must stop the sync")
	}
}

func TestLockExcludes(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, nil)
	a := newClone(t, bare, "a")
	busy := false
	a.step = func(name string) {
		if name == "start" {
			o := a.options()
			o.step, o.Wait = nil, 0
			_, err := Run(o)
			busy = err == ErrBusy
		}
	}
	a.sync()
	if !busy {
		t.Error("two runs at once")
	}
}

func TestImportedHistoryIsNotJudgedAgain(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": "n\n"})
	a := newClone(t, bare, "a")
	a.write("projects/p/facts/old.md", "SECRET-old\n")
	git(t, a.dir, "add", "-A")
	git(t, a.dir, "commit", "-q", "-m", "imported")
	git(t, a.dir, "rm", "-q", "projects/p/facts/old.md")
	git(t, a.dir, "commit", "-q", "-m", "cleaned")
	git(t, a.dir, "update-ref", approvedRefs+"/p", "HEAD")
	head := git(t, a.dir, "rev-parse", "HEAD")
	a.write("facts/x.md", "x\n")
	a.sync()
	git(t, a.dir, "merge-base", "--is-ancestor", head, "origin/master")
}

// A fresh remote for an old local memory: nothing is rewritten or pushed, and
// the person hears about it.
func TestFirstPushWithSecretStops(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, nil)
	a := newClone(t, bare, "a")
	empty := filepath.Join(t.TempDir(), "empty.git")
	git(t, a.dir, "init", "-q", "--bare", empty)
	a.write("facts/s.md", "SECRET-abc\n")
	git(t, a.dir, "add", "-A")
	git(t, a.dir, "commit", "-q", "--no-verify", "-m", "manual")
	git(t, a.dir, "remote", "set-url", "origin", empty)
	git(t, a.dir, "update-ref", "-d", "refs/remotes/origin/master")
	st, err := Run(a.options())
	if err == nil || !st.NeedsAttention(time.Now()) || git(t, empty, "for-each-ref") != "" {
		t.Errorf("%+v %v", st, err)
	}
}
