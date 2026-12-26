package memsync

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func envInt(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return def
}

// Three computers, each mostly in its own project, sometimes in the same file,
// sometimes offline, with runs that die between two steps. CTX_SIM_SEED and
// CTX_SIM_STEPS repeat or lengthen a run.
func TestRandomUse(t *testing.T) {
	seed := envInt("CTX_SIM_SEED", 1)
	rng := rand.New(rand.NewSource(int64(seed)))
	m := world(t, "a", "b", "c")
	online := git(t, m[0].Dir, "remote", "get-url", "origin")
	shared := []string{"projects/web/facts/n0.md", "projects/web/facts/n1.md"}
	written := map[string]string{} // line -> file it was written to
	deleted := map[string]bool{}
	next := 0
	line := func(p string) string {
		next++
		l := fmt.Sprintf("satir-%d.", next)
		written[l] = p
		return l + "\n"
	}
	type death struct{}
	for _, c := range m {
		for _, p := range []string{"README.md", "tasks/OPEN.md", "sessions/CURRENT.md"} {
			c.write("projects/"+c.Host+"/"+p, "iskelet\n")
		}
	}

	for range envInt("CTX_SIM_STEPS", 25) {
		c := m[rng.Intn(3)]
		own := fmt.Sprintf("projects/%s/facts/%d.md", c.Host, rng.Intn(4))
		file := own
		if rng.Intn(5) == 0 {
			file = shared[rng.Intn(len(shared))]
		}
		text := c.read(file)
		lines := strings.SplitAfter(text, "\n")
		lines = lines[:len(lines)-1] // every line ends with a newline
		switch op := rng.Intn(10); {
		case text == "<missing>":
			c.write(file, line(file))
		case op < 5:
			c.write(file, text+line(file))
		case op < 8:
			at := rng.Intn(len(lines))
			c.write(file, strings.Join(slices.Insert(lines, at, line(file)), ""))
		case op == 8 && len(lines) > 1:
			at := rng.Intn(len(lines))
			deleted[strings.TrimSpace(lines[at])] = true
			c.write(file, strings.Join(slices.Delete(lines, at, at+1), ""))
		case file == own:
			for _, l := range lines {
				deleted[strings.TrimSpace(l)] = true
			}
			c.remove(file)
		}

		url := online
		if rng.Intn(5) == 0 {
			url = c.Dir + "-yok"
		}
		git(t, c.Dir, "remote", "set-url", "origin", url)
		dies, step := rng.Intn(4) == 0, rng.Intn(5)
		c.step = func(string) {
			if step--; dies && step < 0 {
				panic(death{})
			}
		}
		func() {
			defer func() {
				if r := recover(); r != nil && r != (death{}) {
					panic(r)
				}
			}()
			if rng.Intn(3) == 0 {
				c.pull()
			} else if rng.Intn(3) > 0 {
				c.send()
			}
		}()
		c.step = nil
	}

	for range 2 {
		for _, c := range m {
			git(t, c.Dir, "remote", "set-url", "origin", online)
			c.send()
			c.pull()
		}
	}
	assertSame(t, m[0], m[1])
	assertSame(t, m[0], m[2])
	m[0].copies() // reports conflict markers
	files := m[0].files()
	all := ""
	for _, text := range files {
		all += text
	}
	for l, p := range written {
		switch {
		case !deleted[l] && !strings.Contains(all, l):
			t.Errorf("seed %d: lost %s of %s", seed, l, p)
		case deleted[l] && !slices.Contains(shared, p) && strings.Contains(files[p], l):
			t.Errorf("seed %d: %s came back in %s", seed, l, p)
		}
	}
}
