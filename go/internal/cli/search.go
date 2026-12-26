package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/core"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// SearchOptions mirrors the Python `ctx search` flags.
type SearchOptions struct {
	Query string
	Repo  string
	All   bool // ignore the scope filter
	Top   int
	Min   float64
	// History also scores the `## Tarihçe` sections. Off by default: a
	// superseded decision must not surface as if it held today.
	History bool
	// Layer picks one layer ("proje" | "genel"); "" is the primary layer only —
	// inside a project the personal layer is never searched unless asked for.
	Layer string
}

type searchHit struct {
	score       float64
	path        string
	validity    string
	description string
	reasons     []string
	matched     int
}

// Search prints the ranked notes for a query.
//
// Candidate generation is OR: a note matching ONE query word is a candidate.
// The old AND rule produced a measured failure — the query "tenant izolasyonu"
// dropped the very note about tenant isolation, because the inflected second
// word did not appear literally. Ranking still rewards full coverage, so AND's
// ordering quality survives without its silent eliminations.
func Search(env Env, opts SearchOptions) int {
	if opts.Top < 0 {
		env.printf("HATA: --top negatif olamaz: %d\n", opts.Top)
		return 2
	}
	var layers []store.Context
	hintPersonal := false
	if opts.Layer != "" {
		ctx, err := store.LoadLayer(opts.Repo, opts.Layer)
		if err != nil {
			env.printf("HATA: %s.\n", err)
			return 2
		}
		layers = []store.Context{ctx}
	} else if layers = store.Layers(opts.Repo); len(layers) > 1 {
		// A project search stays a project search: the personal layer is
		// reached with --layer genel, never paid for by default.
		layers = layers[:1]
		hintPersonal = true
	} else if len(layers) == 0 {
		// Python surumu bu hatayi STDOUT'a basar ve hook'lar ciktiyi oradan
		// okur; akim da davranisin parcasi, stderr'e kaydirilamaz.
		_, err := store.LoadContext(opts.Repo)
		env.printf("HATA: %s.\n", err)
		return 2
	}

	words := queryWords(opts.Query)
	if len(words) == 0 {
		env.printf("HATA: bos sorgu.\n")
		return 2
	}
	phrase := strings.Join(words, " ")

	for _, ctx := range layers {
		hits, err := searchLayer(ctx, opts, words, phrase)
		if err != nil {
			env.errorf("HATA: hafiza okunamadi: %s\n", err)
			return 2
		}
		// The global layer's paths are spelled from $HOME: the agent opens
		// them from a working directory that has nothing to do with them.
		prefix := ""
		if ctx.Layer == store.LayerGlobal {
			prefix = store.TildePath(ctx.MemoryPath) + "/"
		}
		printHits(env, hits, prefix, opts.Top, len(words))
		if hintPersonal && len(hits) == 0 {
			env.printf("(kisisel katmanda aramak icin: --layer genel)\n")
		}
		if !ctx.Personal {
			printArchive(env, ctx, words, phrase)
		}
	}
	return 0
}

// queryWords splits a query into folded words. Sentence punctuation around a
// word is dropped and a suffix after an apostrophe is cut ("yapIT'in"); marks
// inside a word stay, because paths and identifiers are searched too.
func queryWords(query string) []string {
	var words []string
	for _, w := range strings.Fields(query) {
		w = strings.TrimLeft(w, "\"'“”‘’«»([{<¿¡,;:!?…")
		w = strings.TrimRight(w, "\"'“”‘’«»)]}>,;:!?….")
		if i := strings.IndexAny(w, "'’"); i > 1 {
			w = w[:i]
		}
		if w != "" {
			words = append(words, core.Fold(w))
		}
	}
	return words
}

// searchLayer scores one layer's notes for the query.
func searchLayer(ctx store.Context, opts SearchOptions, words []string, phrase string) ([]searchHit, error) {
	scope := store.RepoScope(ctx.Data)
	notes, err := store.LoadNotes(ctx.MemoryPath)
	if err != nil {
		return nil, err
	}

	var hits []searchHit
	for _, n := range notes {
		if !opts.All && !core.Visible(n.FrontMatter, scope, false) {
			continue
		}
		body := n.Body
		if !opts.History {
			body = core.CurrentBody(body)
		}
		score, ok := core.ScoreNote(core.Note{
			RelPath:     n.Rel,
			Title:       n.FrontMatter["title"],
			Tags:        n.FrontMatter["tags"],
			Components:  n.FrontMatter["components"],
			Description: n.FrontMatter["description"],
			Body:        body,
		}, words, phrase)
		if !ok || score.Value < opts.Min {
			continue
		}
		status, noteScope := core.Validity(n.FrontMatter)
		validity := strings.Join(noteScope, ",")
		if validity == "" {
			validity = "evrensel"
			if status == core.StatusArchived {
				validity = "arsiv"
			}
		}
		hits = append(hits, searchHit{
			score:       score.Value,
			path:        n.Rel,
			validity:    validity,
			description: n.FrontMatter["description"],
			reasons:     score.Reasons,
			matched:     score.Matched,
		})
	}

	// Score descending, path ascending on ties — determinism is the point: the
	// same memory and query must always print the same lines.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].path < hits[j].path
	})
	return hits, nil
}

func printHits(env Env, hits []searchHit, prefix string, top, words int) {
	if top < 0 {
		top = 0
	}
	shown := hits
	if len(shown) > top {
		shown = shown[:top]
	}
	for _, h := range shown {
		coverage := ""
		if words > 1 {
			coverage = fmt.Sprintf(" · %d/%d", h.matched, words)
		}
		env.printf("%s%s · %s · [%s]%s · %s\n",
			prefix, h.path, h.validity, strings.Join(h.reasons, "+"), coverage,
			clip(h.description, 120))
	}
	if len(hits) > top {
		env.printf("(+%d sonuç daha — \"--top N\" ile artır)\n", len(hits)-top)
	}
	if len(hits) == 0 {
		env.printf("(eslesme yok)\n")
	}
}

// printArchive lists hits from an INHERITED, non-canonical index (a flat list
// handed over from some earlier system). It runs only when context.yaml names
// one, always after the canonical results, under its own heading and capped at
// five lines: an inherited record must never look like a canonical note.
func printArchive(env Env, ctx store.Context, words []string, phrase string) {
	rel := ctx.Data.Str("archive_index")
	if rel == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(ctx.MemoryPath, rel))
	if err != nil {
		return
	}

	type archiveHit struct {
		matched int
		phrase  bool
		line    string
	}
	var found []archiveHit
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		folded := core.Fold(line)
		n := 0
		for _, w := range words {
			if strings.Contains(folded, w) {
				n++
			}
		}
		if n > 0 {
			found = append(found, archiveHit{n, strings.Contains(folded, phrase), line})
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].matched != found[j].matched {
			return found[i].matched > found[j].matched
		}
		return found[i].phrase && !found[j].phrase
	})
	if len(found) == 0 {
		return
	}

	env.printf("\n--- eski arşiv (%s) ---\n", rel)
	for i, h := range found {
		if i == 5 {
			break
		}
		env.printf("[eski arşiv] %s\n", clip(h.line[2:], 160))
	}
	if len(found) > 5 {
		env.printf("(+%d eski arşiv sonucu daha)\n", len(found)-5)
	}
}
