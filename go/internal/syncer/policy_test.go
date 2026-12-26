package syncer

import (
	"fmt"
	"os"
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
	if a.read("facts/n.md") != want || b.read("facts/n.md") != want || len(a.conflicts()) != 0 {
		t.Errorf("%q %v", a.read("facts/n.md"), a.conflicts())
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

func TestMassDeletionIsHeld(t *testing.T) {
	t.Parallel()
	files := map[string]string{"projects/kucuk/project.yaml": "name: k\nremotes: []\n", "projects/kucuk/facts/a.md": "a\n",
		"projects/dolu/project.yaml": "name: d\nremotes: []\n"}
	for i := 0; i < 20; i++ {
		files[fmt.Sprintf("projects/dolu/facts/n%d.md", i)] = fmt.Sprintf("not %d\n", i)
	}
	bare := newRemote(t, files)
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	os.RemoveAll(a.path("projects/kucuk"))
	for i := 0; i < 12; i++ {
		os.Remove(a.path(fmt.Sprintf("projects/dolu/facts/n%d.md", i)))
	}
	a.write("facts/baska.md", "baska\n")
	st := a.sync()
	b.sync()
	if len(st.Held) != 2 || st.Held[0].Kind() != KindDeletion {
		t.Errorf("held = %v", st.Held)
	}
	if b.read("facts/baska.md") != "baska\n" || b.read("projects/kucuk/facts/a.md") != "a\n" || b.read("projects/dolu/facts/n3.md") != "not 3\n" {
		t.Error("deletions travelled, or the rest did not")
	}
	// Moving everything elsewhere is no deletion.
	os.MkdirAll(b.path("projects/dolu/decisions"), 0o755)
	for i := 0; i < 20; i++ {
		os.Rename(b.path(fmt.Sprintf("projects/dolu/facts/n%d.md", i)), b.path(fmt.Sprintf("projects/dolu/decisions/n%d.md", i)))
	}
	if st := b.sync(); len(st.Held) != 0 {
		t.Errorf("a move was held: %v", st.Held)
	}
	// Confirmed by a person.
	os.RemoveAll(b.path("projects/kucuk"))
	o := b.options()
	o.AllowDeletions = true
	if st, err := Run(o); err != nil || len(st.Held) != 0 {
		t.Errorf("%v %v", st, err)
	}
	if strings.Contains(git(t, b.dir, "ls-tree", "-r", "--name-only", "origin/master"), "kucuk") {
		t.Error("confirmed deletion did not travel")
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
	lock, unlock := a.path("kilit/k.md"), os.FileMode(0o644)
	if runtime.GOOS != "windows" {
		lock, unlock = a.path("kilit"), 0o755
		if os.Getuid() == 0 {
			t.Skip("root writes anywhere")
		}
	}
	os.Chmod(lock, 0o555)
	st := a.sync()
	os.Chmod(lock, unlock)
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
