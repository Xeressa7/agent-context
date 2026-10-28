package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// State files (tasks/, sessions/) are deleted and rewritten by design: a task
// item is removed when the work closes, CURRENT.md keeps only the last tours.
// Whatever durable knowledge lives ONLY there disappears with them. Measured
// on the yapit memory (2026-10-28): an owner decision written inside a task
// item ("KARAR (ürün sahibi 2026-10-26): ...") vanished when the item was
// deleted (d19df0d), and two notes kept stating the opposite for two days;
// tasks/ carried 20 such decision lines, CURRENT.md 116 owner mentions in 101
// tours where the format allows two.
//
// Three gates, all opt-in through the memory's ctx.yaml because the tool does
// not assume the project's language or conventions:
//
//	decision_markers   — a block in a state file that carries one of these
//	                     phrases must also link ([[note]]) to a durable note;
//	                     the decision then survives the block's deletion.
//	current_max_tours  — CURRENT.md holds at most this many tour blocks.
//	(always on)        — a [[link]] in a state file must resolve, and a note's
//	                     `tasks/<file>` reference must name an existing file.

var stateItemStart = regexp.MustCompile(`^ ?(?:[-*+]\s|#|\|)`)

// stateBlocks splits a state file into items: a list item at the left margin,
// a heading or a table row starts a block; indented lines (wrapped text,
// sub-items) continue it; a blank line ends it. Returned line numbers are
// 1-based starts.
func stateBlocks(text string) [][2]string {
	var out [][2]string
	var cur []string
	start := 0
	flush := func() {
		if len(cur) > 0 {
			out = append(out, [2]string{itoa(start), strings.Join(cur, "\n")})
		}
		cur = nil
	}
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if stateItemStart.MatchString(line) || len(cur) == 0 {
			flush()
			start = i + 1
		}
		cur = append(cur, line)
	}
	flush()
	return out
}

func linksKnownNote(block string, stems map[string]bool) bool {
	for _, m := range wikiLinkPattern.FindAllStringSubmatch(block, -1) {
		if stems[strings.TrimSpace(m[1])] {
			return true
		}
	}
	return false
}

// stateFiles lists the active task files plus CURRENT.md, slash-relative.
func stateFiles(memory string) []string {
	var out []string
	_ = filepath.WalkDir(filepath.Join(memory, "tasks"), func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.EqualFold(filepath.Ext(path), ".md") {
			return nil
		}
		if rel, err := filepath.Rel(memory, path); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if _, err := os.Stat(filepath.Join(memory, filepath.FromSlash(currentRel))); err == nil {
		out = append(out, currentRel)
	}
	return out
}

func stateHygieneFindings(memory string, stems map[string]bool) []Finding {
	config := store.MemoryConfig(memory)
	markers := config.List("decision_markers")
	var findings []Finding
	for _, rel := range stateFiles(memory) {
		raw, err := os.ReadFile(filepath.Join(memory, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		text := string(raw)
		for _, m := range wikiLinkPattern.FindAllStringSubmatch(text, -1) {
			if name := strings.TrimSpace(m[1]); !stems[name] {
				findings = append(findings, Finding{Level: "uyari", Path: rel,
					Msg: "cozumlenmeyen wiki-link: [[" + name + "]]"})
			}
		}
		if len(markers) == 0 {
			continue
		}
		for _, b := range stateBlocks(text) {
			hit := ""
			for _, mk := range markers {
				if mk != "" && strings.Contains(b[1], mk) {
					hit = mk
					break
				}
			}
			if hit == "" || linksKnownNote(b[1], stems) {
				continue
			}
			findings = append(findings, Finding{Level: "hata", Path: rel + ":" + b[0],
				Msg: "karar yalniz durum dosyasinda (" + hit + "); madde silinince kaybolur — " +
					"karari decisions/ ya da facts/ notuna yaz ve maddeye [[not]] bagi ver"})
		}
	}
	if limit := config.Int("current_max_tours", 0); limit > 0 {
		if raw, err := os.ReadFile(filepath.Join(memory, filepath.FromSlash(currentRel))); err == nil {
			if n := len(tourBlocks(string(raw))); n > limit {
				findings = append(findings, Finding{Level: "hata", Path: currentRel,
					Msg: itoa(n) + " tur blogu var, en cok " + itoa(limit) + " — kalici bilgiyi nota/tasks'a " +
						"tasi, eski turlari sil (git gecmisinde kalir)"})
			}
		}
	}
	return findings
}

var taskFileRef = regexp.MustCompile(`\btasks/([a-z0-9][a-z0-9-]*[a-z0-9])(?:\.md)?\b`)

// deadTaskRefs: a note pointing at `tasks/<file>` that no longer exists. Task
// files are renamed and merged (47 → 6 on 2026-09-27); the pointer is how a
// reader finds the open work, so a dead one silently orphans it.
func deadTaskRefs(memory, body string) []string {
	var out []string
	seen := map[string]bool{}
	for _, idx := range taskFileRef.FindAllStringSubmatchIndex(body, -1) {
		// A template path (`tasks/bulgu-<tarih>.md`) names a pattern, not a file.
		if rest := body[idx[1]:]; strings.HasPrefix(rest, "-<") || strings.HasPrefix(rest, "-{") {
			continue
		}
		name := body[idx[2]:idx[3]]
		if seen[name] {
			continue
		}
		seen[name] = true
		if _, err := os.Stat(filepath.Join(memory, "tasks", name+".md")); err != nil {
			out = append(out, "tasks/"+name)
		}
	}
	return out
}
