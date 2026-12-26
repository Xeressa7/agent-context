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
	clones  []*clone
	next    int
	alive   map[string]string // token → who wrote it, where
	history []string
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

// retire forgets the tokens in text that are absent from what replaced it.
func (w *world) retire(before, after string) {
	for _, tok := range tokenPattern.FindAllString(before, -1) {
		if !regexp.MustCompile(tok + `\b`).MatchString(after) {
			delete(w.alive, tok)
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
		if old := c.read(p); !strings.HasSuffix(old, "missing>") {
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
		w.retire(before, after)
		c.write(p, after)
		w.log("%s replaces last line of %s with %s", c.name, p, tok)
	case n < 7: // append
		p := pick()
		tok := w.token(c, "append "+p)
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
		w.retire(c.read(p), "")
		os.Remove(c.path(p))
		w.log("%s deletes %s", c.name, p)
	case n == 10: // rename
		p := pick()
		to := fmt.Sprintf("facts/moved-%d.md", w.rng.Intn(4))
		if _, err := os.Stat(c.path(to)); err != nil {
			os.MkdirAll(filepath.Dir(c.path(to)), 0o755)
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
			c.write(k.Original, main+"\nreconciled\n"+c.read(k.Copy))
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
	w := &world{t: t, rng: rand.New(rand.NewSource(seed)), seed: seed, alive: map[string]string{}}
	for _, name := range []string{"win", "linux-1", "linux-2"} {
		w.clones = append(w.clones, newClone(t, bare, name))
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
			c.step = func(name string) {
				if seen++; seen == at {
					w.log("%s during %s:", c.name, name)
					w.act(c)
				}
			}
			c.sync()
			c.step = nil
			w.log("%s sync with an edit inside", c.name)
		default:
			c.sync()
			w.log("%s sync", c.name)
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
