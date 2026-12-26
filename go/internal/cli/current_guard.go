package cli

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// sessions/CURRENT.md is written by hand by every session, and parallel
// sessions overwrite each other: session B reads the file, session A commits
// its own tour block on top, B writes back its stale copy plus its own block
// and commits — A's block is gone. Measured on the yapit memory (2026-10-18,
// 672 commits touching CURRENT.md): this rule fires on 36 of them, e.g.
// 4420dcc dropped tour 65 between the kept 66 and 64, a1cf3b2 replaced one
// session's "(3)" with another session's "(3)"; a few are a session rewriting
// its own tour from scratch (that is what the escape is for). Last 209: none.
//
// Pruning is ordinary, not an accident: the file holds only the last one or
// two tours and sessions delete the oldest by hand in hundreds of commits.
// So the gate does not forbid losing a block; it forbids losing one from the
// WRONG END. New tours go on one end, old ones leave from the other; a block
// that disappears while an older one stays is what an overwrite looks like.
//
// What is compared is HEAD against the INDEX (what this commit will record).
// The pre-commit hook inherits git's environment, so `git commit -a` and
// `git commit <paths>` (temporary index via GIT_INDEX_FILE) are covered too.
// A race that never reaches a commit — both sessions editing the working tree
// before either commits — is invisible to git and therefore to this gate.

const (
	currentRel = "sessions/CURRENT.md"
	// Deliberate deletion of a block that is not at the old end (the product
	// owner shortening the file, a session discarding its own wrong record).
	currentPruneEnv = "CTX_CURRENT_BUDA"
	// A block whose header changed but whose body mostly survived is the same
	// tour, edited by its own session (headers grow: "· pushed", "(commitli)").
	tourBodyKeep = 0.5
)

var tourHeading = regexp.MustCompile(`(?i)^#{1,2}[ \t]+Tur\b`)

type tourBlock struct {
	header string
	body   []string // non-empty, non-heading lines, trimmed
}

func tourBlocks(text string) []tourBlock {
	var out []tourBlock
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		if tourHeading.MatchString(line) {
			out = append(out, tourBlock{header: strings.TrimSpace(line)})
			continue
		}
		s := strings.TrimSpace(line)
		if len(out) == 0 || s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		out[len(out)-1].body = append(out[len(out)-1].body, s)
	}
	return out
}

// survives reports whether block b of one version is still present in the
// other: same header, or most of its body lines still there.
func survives(b tourBlock, headers map[string]bool, lines map[string]bool) bool {
	if headers[b.header] {
		return true
	}
	if len(b.body) == 0 {
		return false
	}
	kept := 0
	for _, l := range b.body {
		if lines[l] {
			kept++
		}
	}
	return float64(kept)/float64(len(b.body)) >= tourBodyKeep
}

func blockIndex(text string) (map[string]bool, map[string]bool) {
	headers := map[string]bool{}
	for _, b := range tourBlocks(text) {
		headers[b.header] = true
	}
	lines := map[string]bool{}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		lines[strings.TrimSpace(l)] = true
	}
	return headers, lines
}

// overwrittenTours returns the headers of tour blocks that exist in `before`,
// are gone from `after`, and did NOT leave from the old end of the file.
//
// The old end is the bottom (newest tour on top — yapit's convention and the
// default) unless `after` visibly appends at the bottom: its last block is new
// and its first block is an old one. Then the old end is the top.
func overwrittenTours(before, after string) []string {
	old := tourBlocks(before)
	if len(old) == 0 {
		return nil
	}
	newBlocks := tourBlocks(after)
	afterHeaders, afterLines := blockIndex(after)
	beforeHeaders, beforeLines := blockIndex(before)

	lost := make([]bool, len(old))
	anyLost := false
	for i, b := range old {
		lost[i] = !survives(b, afterHeaders, afterLines)
		anyLost = anyLost || lost[i]
	}
	if !anyLost {
		return nil
	}

	appendsAtBottom := len(newBlocks) > 1 &&
		!survives(newBlocks[len(newBlocks)-1], beforeHeaders, beforeLines) &&
		survives(newBlocks[0], beforeHeaders, beforeLines)

	// Legitimate pruning removes a contiguous run at the old end; everything
	// lost outside that run is reported.
	var out []string
	if appendsAtBottom {
		i := 0
		for i < len(old) && lost[i] {
			i++
		}
		for ; i < len(old); i++ {
			if lost[i] {
				out = append(out, old[i].header)
			}
		}
	} else {
		j := len(old) - 1
		for j >= 0 && lost[j] {
			j--
		}
		for i := 0; i <= j; i++ {
			if lost[i] {
				out = append(out, old[i].header)
			}
		}
	}
	return out
}

// gitIn runs git inside the memory repo; ok is false on any failure (no git,
// no repo, no HEAD, path absent) — the gate then stays silent.
func gitIn(dir string, args ...string) (string, bool) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return out.String(), true
}

// movedElsewhere: a header that now lives in another tracked file of the
// memory (an archive such as sessions/ARCHIVE.md) was moved, not lost.
func movedElsewhere(memory, header string) bool {
	_, ok := gitIn(memory, "grep", "--cached", "-q", "-F", "-e", header,
		"--", ".", ":(exclude)"+currentRel)
	return ok
}

func currentTourFindings(memory string) []Finding {
	if v := strings.TrimSpace(os.Getenv(currentPruneEnv)); v != "" && v != "0" {
		return nil
	}
	// Only the memory's OWN repository counts: its own, or the shared one it is
	// a folder of. A memory that is a plain directory inside some other repo (a
	// test temp dir under a home repo) must not be compared against that repo's
	// HEAD.
	shared := store.InShared(memory)
	memory = brain.Physical(memory)
	if prefix, ok := gitIn(memory, "rev-parse", "--show-prefix"); !ok || (strings.TrimSpace(prefix) != "" && !shared) {
		return nil
	}
	before, ok := gitIn(memory, "show", "HEAD:./"+currentRel)
	if !ok {
		return nil
	}
	after, ok := gitIn(memory, "show", ":./"+currentRel)
	if !ok {
		after = "" // removed from the index: every block is gone
	}
	var findings []Finding
	for _, h := range overwrittenTours(before, after) {
		if movedElsewhere(memory, h) {
			continue
		}
		findings = append(findings, Finding{Level: "hata", Path: currentRel,
			Msg: "tur blogu kayboluyor (HEAD'de vardi, daha eski tur duruyor — paralel oturum ezmis olabilir): " +
				clip(h, 80) + " · geri getir: git show HEAD:" + currentRel +
				" · bilerek siliyorsan: " + currentPruneEnv + "=1 git commit ..."})
	}
	return findings
}

// gitFeed runs git with input and returns raw output.
func gitFeed(dir, input string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Output()
}
