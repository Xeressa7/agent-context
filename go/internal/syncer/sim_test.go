package syncer

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The simulation: three computers, random edits (also in the middle of a
// sync), same-line edits, deletes, renames, offline periods and crashes. Every
// line carries a unique token. A token may only disappear when somebody who
// had it on screen removed it; anything else is a lost line.

var tokenPattern = regexp.MustCompile(`tok-\d+`)

type world struct {
	t       *testing.T
	rng     *rand.Rand
	seed    int64
	bare    string
	clones  []*clone
	next    int
	alive   map[string]string          // token → who wrote it, where
	dead    map[string]removal         // token → who deleted it while nobody else was changing it
	seen    map[*clone]map[string]bool // every version of a file a clone ever held
	atStart map[string]string          // during a sync: the files as its clone last could have read them
	history []string
}

type removal struct {
	by         *clone
	path, what string
}

func (w *world) token(c *clone, what string) string {
	w.next++
	tok := fmt.Sprintf("tok-%d", w.next)
	w.alive[tok] = c.name + " " + what
	return tok
}

func (w *world) log(format string, a ...any) {
	w.history = append(w.history, fmt.Sprintf(format, a...))
}

func tokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range tokenPattern.FindAllString(text, -1) {
		out[tok] = true
	}
	return out
}

// retire records a deliberate removal from file p. The token must stay away for
// good when everybody else, the remote included, holds it only in that file and
// in a version this clone has seen; if not, somebody changed or moved it at the
// same time and either outcome is fine.
func (w *world) retire(c *clone, p, before, after string) {
	w.look(c)
	// A version that arrived a moment ago cannot have been read: removing it is
	// a race with the other computer, and the newer version wins.
	unread := w.atStart != nil && w.atStart[p] != before
	kept := tokens(after)
	elsewhere := map[string]bool{}
	places := []map[string]string{c.files(), w.remoteFiles()}
	for _, other := range w.clones {
		if other != c {
			places = append(places, other.files())
		}
	}
	for i, files := range places {
		for path, text := range files {
			if path == p {
				if i == 0 || w.seen[c][text] {
					continue
				}
				text += before // the same file is being changed elsewhere
			}
			for tok := range tokens(text) {
				elsewhere[tok] = true
			}
		}
	}
	for tok := range tokens(before) {
		if kept[tok] {
			continue
		}
		who := w.alive[tok]
		delete(w.alive, tok)
		if !unread && !elsewhere[tok] {
			w.dead[tok] = removal{c, p, c.name + " removed it, written by " + who}
		}
	}
}

func (w *world) remoteFiles() map[string]string {
	out := map[string]string{}
	if w.bare == "" {
		return out
	}
	r := &repo{dir: w.bare, gitDir: w.bare}
	files, err := r.tree("master")
	if err != nil {
		w.t.Fatal(err)
	}
	var oids []string
	for _, e := range files {
		oids = append(oids, e.oid)
	}
	data, err := r.blobs(oids)
	if err != nil {
		w.t.Fatal(err)
	}
	for p, e := range files {
		out[p] = string(data[e.oid])
	}
	return out
}

func (w *world) look(c *clone) {
	for _, text := range c.files() {
		w.seen[c][text] = true
	}
}

// touch: a clone that has not heard of a removal changes the same text.
func (w *world) touch(c *clone, p, before string) {
	for tok := range tokens(before) {
		delete(w.dead, tok)
	}
	for tok, d := range w.dead {
		if d.path == p && d.by != c { // it may be writing over an older version
			delete(w.dead, tok)
		}
	}
}

func (w *world) notes(c *clone) []string {
	var out []string
	for p := range c.files() {
		if strings.HasSuffix(p, ".md") && !isConflictCopy(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (w *world) act(c *clone) {
	defer w.look(c)
	log := "projects/p/sessions/capture-log.jsonl"
	notes := w.notes(c)
	pick := func() string {
		if len(notes) == 0 {
			return "facts/seed.md"
		}
		return notes[w.rng.Intn(len(notes))]
	}
	switch n := w.rng.Intn(12); {
	case n < 2: // new note; two computers may choose the same name
		p := fmt.Sprintf("projects/p/facts/not-%d.md", w.rng.Intn(5))
		tok := w.token(c, "new "+p)
		text := note(tok, "line "+tok+"\n\nshared slot\n")
		w.touch(c, p, "")
		if old := c.read(p); !strings.HasSuffix(old, "missing>") {
			w.touch(c, p, old)
			text = old + "\nmore " + tok + "\n"
		}
		c.write(p, text)
		w.log("%s writes %s %s", c.name, p, tok)
	case n < 5: // same line on every computer
		p := pick()
		before := c.read(p)
		lines := strings.Split(strings.TrimSuffix(before, "\n"), "\n")
		tok := w.token(c, "line in "+p)
		lines[len(lines)-1] = "slot now holds the value " + tok
		after := strings.Join(lines, "\n") + "\n"
		w.retire(c, p, before, after)
		w.touch(c, p, after)
		c.write(p, after)
		w.log("%s replaces last line of %s with %s", c.name, p, tok)
	case n < 7: // append
		p := pick()
		tok := w.token(c, "append "+p)
		w.touch(c, p, c.read(p))
		c.write(p, c.read(p)+"\nappended "+tok+"\n")
		w.log("%s appends %s to %s", c.name, tok, p)
	case n < 9: // append-only log
		tok := w.token(c, "log")
		text := ""
		if old := c.read(log); !strings.HasSuffix(old, "missing>") {
			text = old
		}
		c.write(log, text+`{"n": "`+tok+"\"}\n")
		w.log("%s logs %s", c.name, tok)
	case n == 9: // delete
		p := pick()
		w.retire(c, p, c.read(p), "")
		os.Remove(c.path(p))
		w.log("%s deletes %s", c.name, p)
	case n == 10: // rename
		p := pick()
		to := fmt.Sprintf("facts/moved-%d.md", w.rng.Intn(4))
		if _, err := os.Stat(c.path(to)); err != nil {
			os.MkdirAll(filepath.Dir(c.path(to)), 0o755)
			w.touch(c, p, c.read(p))
			w.touch(c, to, "")
			if os.Rename(c.path(p), c.path(to)) == nil {
				w.log("%s renames %s to %s", c.name, p, to)
			}
		}
	default: // reconcile one kept copy
		if copies := Conflicts(c.dir); len(copies) > 0 {
			k := copies[w.rng.Intn(len(copies))]
			main := c.read(k.Original)
			if strings.HasSuffix(main, "missing>") {
				main = ""
			}
			w.touch(c, k.Original, main+c.read(k.Copy))
			// Named, so that two clones doing the same are not taken for one that
			// has seen the other's work.
			c.write(k.Original, main+"\nreconciled on "+c.name+"\n"+c.read(k.Copy))
			os.Remove(c.path(k.Copy))
			w.log("%s reconciles %s", c.name, k.Copy)
		}
	}
}

func (c *clone) setOffline(off bool) {
	p := c.path(".git/config")
	raw, _ := os.ReadFile(p)
	text := strings.ReplaceAll(string(raw), "remote.git-off", "remote.git")
	if off {
		text = strings.ReplaceAll(text, "remote.git", "remote.git-off")
	}
	os.WriteFile(p, []byte(text), 0o644)
}

func simulate(t *testing.T, seed int64, turns int) {
	bare := newRemote(t, map[string]string{"facts/seed.md": note("Seed", "body\n")})
	w := &world{t: t, bare: bare, rng: rand.New(rand.NewSource(seed)), seed: seed, alive: map[string]string{},
		dead: map[string]removal{}, seen: map[*clone]map[string]bool{}}
	for _, name := range []string{"win", "linux-1", "linux-2"} {
		c := newClone(t, bare, name)
		w.clones = append(w.clones, c)
		w.seen[c] = map[string]bool{}
		w.look(c)
	}
	offline := map[*clone]bool{}
	for i := 0; i < turns; i++ {
		c := w.clones[w.rng.Intn(len(w.clones))]
		for n := w.rng.Intn(3); n >= 0; n-- {
			w.act(c)
		}
		if w.rng.Intn(6) == 0 {
			offline[c] = !offline[c]
			c.setOffline(offline[c])
			w.log("%s offline=%v", c.name, offline[c])
		}
		switch w.rng.Intn(4) {
		case 0:
			n := 1 + w.rng.Intn(16)
			died := c.syncCrash("*", n)
			w.log("%s sync, crash at step %d: %v", c.name, n, died)
		case 1:
			at := 1 + w.rng.Intn(14)
			seen := 0
			had := c.files()
			c.step = func(name string) {
				if seen++; seen == at {
					w.log("%s during %s:", c.name, name)
					w.atStart = had
					w.act(c)
					w.atStart = nil
				}
			}
			c.sync()
			c.step = nil
			w.log("%s sync with an edit inside", c.name)
		default:
			c.sync()
			w.log("%s sync", c.name)
		}
		if tok := os.Getenv("SIM_TOKEN"); tok != "" { // where is it after each turn
			w.log("  %s: here %v, remote %v", tok, holders(c.files(), tok), holders(w.remoteFiles(), tok))
		}
	}
	for _, c := range w.clones {
		c.setOffline(false)
	}
	converge(w.clones...)
	assertSame(t, w.clones...)
	for _, c := range w.clones {
		assertNoMarkers(t, c)
	}
	present := map[string]bool{}
	for _, tok := range tokenPattern.FindAllString(w.clones[0].all(), -1) {
		present[tok] = true
	}
	for tok, who := range w.alive {
		if !present[tok] {
			t.Errorf("seed %d: lost %s (%s)", seed, tok, who)
		}
	}
	for p, text := range w.clones[0].files() {
		if isConflictCopy(p) {
			continue
		}
		for tok := range tokens(text) {
			if who := w.dead[tok].what; who != "" {
				t.Errorf("seed %d: %s came back in %s (%s)", seed, tok, p, who)
			}
		}
	}
	if len(w.alive) == 0 {
		t.Error("nothing was checked")
	}
	if t.Failed() {
		t.Logf("history of seed %d:\n%s", seed, strings.Join(w.history, "\n"))
	}
}

func TestSimulation(t *testing.T) {
	seeds, turns := 12, 40
	if sampled() {
		seeds, turns = 2, 10
	}
	if n, err := strconv.Atoi(os.Getenv("SYNC_SIM_SEEDS")); err == nil {
		seeds = n
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			t.Parallel()
			simulate(t, seed, turns)
		})
	}
}

func holders(files map[string]string, tok string) (out []string) {
	for p, text := range files {
		if tokens(text)[tok] {
			out = append(out, p)
		}
	}
	return out
}

// Computers used one after the other behave like a single one: same files,
// nothing back that was deleted. Dropping exactly the block that just arrived
// may leave a copy; it never changes the file.
func TestTurnTakingEqualsOneComputer(t *testing.T) {
	seeds, turns := 20, 25
	if sampled() {
		seeds, turns = 1, 8
	}
	if n, err := strconv.Atoi(os.Getenv("SYNC_SIM_SEEDS")); err == nil {
		seeds = n
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			t.Parallel()
			seedFiles := map[string]string{"facts/seed.md": note("Seed", "body\n"),
				"sessions/CURRENT.md": "# Current\n\n## Tur 1\n\n- Durum: test edildi\n- is bir\n"}
			bare := newRemote(t, seedFiles)
			rng := rand.New(rand.NewSource(seed))
			one := newClone(t, bare, "one")
			clones := []*clone{newClone(t, bare, "a"), newClone(t, bare, "b"), newClone(t, bare, "c")}
			w := &world{t: t, seed: seed, alive: map[string]string{}, dead: map[string]removal{}, seen: map[*clone]map[string]bool{}}
			for _, c := range append(clones, one) {
				w.seen[c] = map[string]bool{}
			}
			for i := 2; i < turns; i++ {
				c := clones[rng.Intn(len(clones))]
				c.sync()
				if i%2 == 0 { // the session file: newest entry on top, two kept
					entry := fmt.Sprintf("## Tur %d\n\n- Durum: %s\n- is %d\n", i, []string{"test edildi", "push edildi"}[rng.Intn(2)], i)
					for _, x := range []*clone{c, one} {
						_, old, _ := strings.Cut(x.read("sessions/CURRENT.md"), "## ")
						parts := strings.SplitN("## "+old, "\n## ", 3)
						x.write("sessions/CURRENT.md", "# Current\n\n"+entry+"\n"+strings.TrimRight(parts[0], "\n")+"\n")
					}
				} else { // the same random action on both sides
					action, next := rng.Int63(), w.next
					for _, x := range []*clone{c, one} {
						w.rng, w.next = rand.New(rand.NewSource(action)), next
						w.act(x)
					}
				}
				c.sync()
			}
			converge(clones...)
			assertSame(t, clones...)
			got, want := clones[0].files(), one.files()
			for p := range got {
				if isConflictCopy(p) {
					delete(got, p)
				}
			}
			delete(got, ".gitignore")
			delete(got, ".gitattributes")
			for p, text := range want {
				if got[p] != text {
					t.Errorf("seed %d: %s differs from one computer:\n%q\n%q", seed, p, got[p], text)
				}
				delete(got, p)
			}
			for p := range got {
				t.Errorf("seed %d: extra %s", seed, p)
			}
		})
	}
}
