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

var allSteps = []string{"start", "blobs", "commit", "committed", "fetched", "merged", "apply", "applied", "advanced", "push", "pushed"}

// sampled runs part of the matrix where a process costs ~50 ms. SYNC_FULL=1
// runs all of it; elsewhere it always does.
func sampled() bool { return runtime.GOOS == "windows" && os.Getenv("SYNC_FULL") == "" }

const longBase = "first line of the note as it was\n\nmiddle line of the note as it was\n\nlast line of the note as it was\n"

func assertSurvives(t *testing.T, c *clone, texts ...string) {
	t.Helper()
	all := c.all()
	for _, text := range texts {
		if !strings.Contains(all, text) {
			t.Errorf("%s lost %q:\n%s", c.name, text, all)
		}
	}
}

// An agent writes while a sync is at any of its steps. Neither the edit nor
// what the other computer sent may disappear.
func TestEditDuringEachStep(t *testing.T) {
	t.Parallel()
	kinds := []string{"append", "stale overwrite", "delete", "atomic replace"}
	for i, step := range allSteps {
		for k, kind := range kinds {
			if sampled() && (i%2 == 0 || k != i/2%len(kinds)) {
				continue
			}
			t.Run(step+"/"+kind, func(t *testing.T) {
				t.Parallel()
				bare := newRemote(t, map[string]string{"facts/n.md": longBase, "facts/other.md": longBase})
				a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
				b.write("facts/n.md", strings.Replace(longBase, "first line", "remote edit of the first line", 1))
				b.sync()
				a.write("facts/other.md", longBase+"local edit made before the sync\n")
				done := false
				a.step = func(name string) {
					if name != step || done {
						return
					}
					done = true
					switch kind {
					case "append":
						a.write("facts/n.md", a.read("facts/n.md")+"edit made during the sync\n")
					case "stale overwrite":
						a.write("facts/n.md", longBase+"edit made during the sync\n")
					case "atomic replace":
						a.write("facts/n.md.new", a.read("facts/n.md")+"edit made during the sync\n")
						if err := os.Rename(a.path("facts/n.md.new"), a.path("facts/n.md")); err != nil {
							t.Error(err)
						}
					case "delete":
						a.write("facts/n2.md", "edit made during the sync\n")
						os.Remove(a.path("facts/other.md"))
					}
				}
				a.sync()
				a.step = nil
				if !done {
					t.Fatalf("step %s never ran", step)
				}
				converge(a, b)
				assertSame(t, a, b)
				assertNoMarkers(t, a)
				assertSurvives(t, a, "edit made during the sync", "remote edit of the first line")
				if kind != "delete" {
					assertSurvives(t, a, "local edit made before the sync")
				}
			})
		}
	}
}

// The process dies at every step, with both sides changed.
func TestCrashAtEachStep(t *testing.T) {
	t.Parallel()
	for i, step := range allSteps {
		for _, n := range []int{1, 2} {
			if sampled() && (n > 1 || i%2 == 1) {
				continue
			}
			t.Run(fmt.Sprint(step, n), func(t *testing.T) {
				t.Parallel()
				bare := newRemote(t, map[string]string{"facts/n.md": longBase, "facts/x.md": longBase, "facts/gone.md": "g\n"})
				a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
				b.write("facts/n.md", "remote version of the whole note\n")
				b.write("facts/x.md", strings.Replace(longBase, "first line", "remote edit of the first line", 1))
				b.write("facts/new.md", "remote new note\n")
				os.Remove(b.path("facts/gone.md"))
				b.sync()
				a.write("facts/n.md", "local version of the whole note\n")
				a.write("facts/x.md", strings.Replace(longBase, "last line", "local edit of the last line", 1))
				died := a.syncCrash(step, n)
				if n == 1 && !died {
					t.Fatalf("step %s never ran", step)
				}
				a.write("facts/after.md", "written after the crash\n")
				converge(a, b)
				assertSame(t, a, b)
				assertNoMarkers(t, a)
				assertSurvives(t, a, "remote version of the whole note", "local version of the whole note",
					"remote edit of the first line", "local edit of the last line", "remote new note", "written after the crash")
				if _, err := os.Stat(a.path("facts/gone.md")); err == nil {
					t.Error("deleted note came back")
				}
			})
		}
	}
}

// Programs append and rewrite without pause while syncs run.
func TestWritersNeverPause(t *testing.T) {
	t.Parallel()
	log := "sessions/capture-log.jsonl"
	bare := newRemote(t, map[string]string{log: "{\"n\": \"start\"}\n", "facts/n.md": longBase})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	stop := make(chan struct{})
	finished := make(chan []string)
	go func() {
		var wrote []string
		for i := 0; ; i++ {
			select {
			case <-stop:
				finished <- wrote
				return
			default:
			}
			line := fmt.Sprintf("{\"n\": \"local-%04d\"}", i)
			f, err := os.OpenFile(a.path(log), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
			if err == nil {
				if _, err = f.WriteString(line + "\n"); err == nil {
					wrote = append(wrote, line)
				}
				f.Close()
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()
	var remote []string
	for i := 0; i < 3; i++ {
		line := fmt.Sprintf("{\"n\": \"remote-%d\"}", i)
		remote = append(remote, line)
		b.write(log, b.read(log)+line+"\n")
		b.sync()
		_, _ = Run(a.options()) // may give up under constant writes; must not lose
	}
	close(stop)
	wrote := <-finished
	converge(a, b)
	assertSame(t, a, b)
	all := a.all()
	lost := 0
	for _, line := range append(wrote, remote...) {
		if !strings.Contains(all, line) {
			lost++
		}
	}
	if lost > 0 || len(wrote) < 20 {
		t.Errorf("%d of %d lines lost", lost, len(wrote)+len(remote))
	}
}

// A program that opened the file before the swap writes to the old one later.
func TestLateWriteToDisplacedFile(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"facts/n.md": longBase})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	b.write("facts/n.md", strings.Replace(longBase, "first line", "remote edit of the first line", 1))
	b.sync()
	f, err := os.OpenFile(a.path("facts/n.md"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = Run(a.options())
	if _, err := f.WriteString("late line from an open handle\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	converge(a, b)
	assertSame(t, a, b)
	assertSurvives(t, b, "late line from an open handle", "remote edit of the first line")
}

func TestExchangeNeverDestroys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	slot, target := filepath.Join(dir, "slot"), filepath.Join(dir, "target")
	os.WriteFile(slot, []byte("new"), 0o644)
	os.WriteFile(target, []byte("old"), 0o644)
	if err := exchange(slot, target); err != nil {
		t.Fatal(err)
	}
	x, _ := os.ReadFile(slot)
	y, _ := os.ReadFile(target)
	if string(x) != "old" || string(y) != "new" {
		t.Errorf("slot=%q target=%q", x, y)
	}
	if err := moveNoReplace(slot, target); err == nil {
		t.Error("moveNoReplace replaced a file")
	}
}

const identity = "name: tool\nremotes: [%s]\n"

// Two offline computers write the first note of the same unknown project.
func TestSameProjectCreatedTwice(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, nil)
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	for _, c := range []*clone{a, b} {
		c.write("projects/tool/project.yaml", fmt.Sprintf(identity, "github.com/me/tool"))
		c.write("projects/tool/tasks/OPEN.md", "# open\n")
		c.write("projects/tool/facts/"+c.name+".md", "note from "+c.name+"\n")
	}
	converge(a, b)
	assertSame(t, a, b)
	assertSurvives(t, a, "note from a", "note from b")
	if dirs, _ := os.ReadDir(a.path("projects")); len(dirs) != 1 || len(a.conflicts()) != 0 {
		t.Errorf("projects: %v conflicts: %v", dirs, a.conflicts())
	}
}

// The same project got another folder name because the first was taken there.
func TestSameProjectUnderTwoNames(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, nil)
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("projects/tool/project.yaml", fmt.Sprintf(identity, "github.com/me/tool"))
	a.write("projects/tool/facts/a.md", "note from a\n")
	b.write("projects/me-tool/project.yaml", fmt.Sprintf(identity, "github.com/me/tool, github.com/me/part"))
	b.write("projects/me-tool/facts/b.md", "note from b\n")
	converge(a, b)
	assertSame(t, a, b)
	if !strings.Contains(a.read("projects/tool/facts/b.md"), "note from b") || !strings.Contains(a.read("projects/tool/facts/a.md"), "note from a") {
		t.Errorf("not one folder:\n%s", a.all())
	}
	if !strings.Contains(a.read("projects/tool/project.yaml"), "[github.com/me/part, github.com/me/tool]") {
		t.Errorf("remotes: %s", a.read("projects/tool/project.yaml"))
	}
}

// Different projects that happen to share a repository name stay apart.
func TestDifferentProjectsUnderOneName(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, nil)
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("projects/tool/project.yaml", fmt.Sprintf(identity, "github.com/me/tool"))
	a.write("projects/tool/facts/n.md", "note from a\n")
	b.write("projects/tool/project.yaml", fmt.Sprintf(identity, "github.com/work/tool"))
	b.write("projects/tool/facts/n.md", "note from b\n")
	converge(a, b)
	assertSame(t, a, b)
	if a.read("projects/tool/facts/n.md") != "note from a\n" || a.read("projects/work-tool/facts/n.md") != "note from b\n" {
		t.Errorf("projects were mixed:\n%s", a.all())
	}
}

// Both computers add a part to the project's identity file.
func TestProjectRemotesMerge(t *testing.T) {
	t.Parallel()
	bare := newRemote(t, map[string]string{"projects/tool/project.yaml": fmt.Sprintf(identity, "github.com/me/tool")})
	a, b := newClone(t, bare, "a"), newClone(t, bare, "b")
	a.write("projects/tool/project.yaml", fmt.Sprintf(identity, "github.com/me/a, github.com/me/tool"))
	b.write("projects/tool/project.yaml", fmt.Sprintf(identity, "github.com/me/b, github.com/me/tool"))
	converge(a, b)
	assertSame(t, a, b)
	if got := a.read("projects/tool/project.yaml"); !strings.Contains(got, "github.com/me/a, github.com/me/b, github.com/me/tool") || len(a.conflicts()) != 0 {
		t.Errorf("%s %v", got, a.conflicts())
	}
}
