package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/core"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// STALE BY DATE: a note is suspect when a code file it names changed AFTER the
// note was last touched. This is layer 1 of staleness detection: deterministic,
// cheap, and REPORT-ONLY — it never edits a note and never changes an exit code
// (the judgement is the agent's, see close.go).
//
// Why dates and not anchors: anchors (`verified_commit`, symbol lists) must be
// maintained by hand and nobody does (validate.go: "anchors do not exist yet").
// The file → note mapping already exists — recall uses it — and git already
// knows when each side last changed. The case that motivated it (yapit,
// 2026-10-26): `facts/yds-sorun-kayitlari.md` last committed 10-24 22:53, the
// scraper code it describes changed 10-25 10:36; the note was wrong for a day
// and was found by accident.
//
// File dates alone are noisy: on yapit a two-day window flagged 137 notes,
// because a pitfall naming `preview.py` as its example fires on every commit
// to `preview.py`. So a flag is STRONG only when the changed lines carry an
// identifier the note itself names (`FIRMA_SORUN_GECIS`, `_grup_oku`); the
// rest are WEAK and hidden unless asked for.
//
// What it cannot see: a change that makes a note wrong without touching the
// files it names, and a note edit that did not fix the claim. A flag means
// "look", not "wrong".

const (
	// staleDefaultWindow is the session window when no capture decision exists.
	staleDefaultWindow = 7 * 24 * time.Hour
	// staleMaxTargets: a path reference resolving to more files than this is
	// not about one file (`app/__init__.py` in a monorepo).
	staleMaxTargets = 3
	staleShowTop    = 8
	// staleSymbolNotes: an identifier named by more notes than this says
	// nothing about WHICH note (yapit: `yibfId`, `tenant_id`, `POST`).
	staleSymbolNotes = 3
)

// StaleOptions configures `ctx stale`.
type StaleOptions struct {
	Repo  string
	All   bool   // every commit since each note's own date, not just this session's
	Since string // explicit window start: YYYY-MM-DD or YYYY-MM-DDTHH:MM
	Top   int    // notes shown; 0 = all
	Weak  bool   // also list notes whose named symbols the change did not touch
	// NoLost skips layer 2 (lost.go): notes naming an identifier or file that
	// is gone from the code. It is window-independent and runs by default.
	NoLost bool
}

type codeRepo struct{ name, dir string }

type codeCommit struct {
	hash, subject string
	when          time.Time
}

// staleHit is one note with the files that changed after it.
type staleHit struct {
	rel     string
	noteAt  time.Time
	changes []staleChange
	strong  bool // some change touched a symbol the note names
}

type staleChange struct {
	file    string // repo/path
	latest  codeCommit
	count   int      // commits to this file after the note
	symbols []string // note symbols on the changed lines
}

// Stale prints the report.
func Stale(env Env, opts StaleOptions) int {
	ctx, err := store.LoadContext(opts.Repo)
	if err != nil {
		env.printf("HATA: %s.\n", err)
		return 2
	}
	if ctx.Personal {
		env.printf("kisisel hafiza (%s): karsilastirilacak kod yok — stale kontrolu kapali.\n",
			store.TildePath(ctx.MemoryPath))
		return 0
	}
	repo := opts.Repo
	if repo == "" {
		if wd, err := os.Getwd(); err == nil {
			repo = wd
		}
	}
	var since time.Time
	window := "bu oturum (son capture kararindan beri)"
	switch {
	case opts.All:
		window = "tum gecmis (her notun kendi tarihinden beri)"
	case opts.Since != "":
		since, err = parseSince(opts.Since)
		if err != nil {
			env.printf("HATA: --since tarihi okunamadi: %s (YYYY-MM-DD ya da YYYY-MM-DDTHH:MM)\n", opts.Since)
			return 2
		}
		window = since.Format("2006-01-02 15:04") + " sonrasi"
	default:
		since = sessionStart(ctx.MemoryPath)
	}
	hits, err := StaleNotes(ctx, repo, since)
	if err != nil {
		env.printf("HATA: %s\n", err)
		return 2
	}
	if len(hits) == 0 {
		env.printf("✓ bayat aday yok · %s\n", window)
	} else {
		printStale(env, ctx, hits, window, opts.Top, opts.Weak)
	}
	if !opts.NoLost {
		lost, err := LostSymbols(ctx, repo)
		if err != nil {
			env.printf("HATA: %s\n", err)
			return 2
		}
		env.printf("\n")
		printLost(env, ctx, lost, opts.Top)
	}
	return 0
}

// sessionStart is the last capture decision: what came after it is this
// session's work.
func sessionStart(memory string) time.Time {
	records := readCaptureLog(memory)
	for i := len(records) - 1; i >= 0; i-- {
		if t, err := time.ParseInLocation("2006-01-02T15:04:05", records[i].Timestamp, time.Local); err == nil {
			return t
		}
	}
	return time.Now().Add(-staleDefaultWindow)
}

func parseSince(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, os.ErrInvalid
}

// StaleNotes lists notes naming a file with a commit after both `since` and the
// note's own last change. A zero `since` means "since the note's date".
func StaleNotes(ctx store.Context, repo string, since time.Time) ([]staleHit, error) {
	repos, err := stalenessRepos(ctx, repo)
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return nil, nil
	}
	notes, err := store.LoadNotes(ctx.MemoryPath)
	if err != nil {
		return nil, err
	}
	noteAt := noteTimes(ctx.MemoryPath, notes)

	logSince := since
	if logSince.IsZero() {
		logSince = time.Now()
		for _, t := range noteAt {
			if t.Before(logSince) {
				logSince = t
			}
		}
	}
	// file key (repo/path, lower-case) → its commits after logSince, newest first.
	changed := map[string][]codeCommit{}
	for _, r := range repos {
		for key, commits := range repoCommits(r, logSince) {
			changed[key] = commits
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	currentKeys := map[string]bool{}
	for _, r := range repos {
		for _, f := range strings.Split(git(r.dir, "-c", "core.quotepath=off", "ls-files"), "\n") {
			if f = strings.TrimSpace(f); f != "" {
				currentKeys[strings.ToLower(r.name+"/"+f)] = true
			}
		}
	}
	// A file deleted or renamed after the note is no longer in ls-files; its
	// old path is only reachable through the change set, as a second stage.
	historyKeys := map[string]bool{}
	for key := range changed {
		historyKeys[key] = true
	}
	buildKeys := func(keys map[string]bool) ([]string, map[string][]string) {
		files := make([]string, 0, len(keys))
		byBase := map[string][]string{}
		for key := range keys {
			files = append(files, key)
			base := key[strings.LastIndex(key, "/")+1:]
			byBase[base] = append(byBase[base], key)
		}
		sort.Strings(files)
		return files, byBase
	}
	currentFiles, currentByBase := buildKeys(currentKeys)
	historyFiles, historyByBase := buildKeys(historyKeys)

	scope := store.RepoScope(ctx.Data)
	var visible []store.Note
	symbolNotes := map[string]int{}
	for _, n := range notes {
		if core.Visible(n.FrontMatter, scope, false) {
			visible = append(visible, n)
			for tok := range noteSymbols(core.CurrentBody(n.Body)) {
				symbolNotes[tok]++
			}
		}
	}
	diffs := map[string]map[string]map[string]bool{} // file key → commit → tokens
	var hits []staleHit
	for _, n := range visible {
		at, ok := noteAt[n.Rel]
		if !ok {
			continue
		}
		current := core.CurrentBody(n.Body)
		refs := fileRefs(current)
		symbols := noteSymbols(current)
		for tok := range symbols {
			if symbolNotes[tok] > staleSymbolNotes {
				delete(symbols, tok)
			}
		}
		distinct := map[string]bool{}
		for _, ref := range refs {
			distinct[ref[strings.LastIndex(ref, "/")+1:]] = true
		}
		seen := map[string]bool{}
		var changes []staleChange
		strong := false
		for _, ref := range refs {
			for _, key := range resolveRef(ref, currentFiles, currentByBase, historyFiles, historyByBase, len(distinct)) {
				if seen[key] {
					continue
				}
				seen[key] = true
				var after []codeCommit
				for _, c := range changed[key] {
					if c.when.After(at) && c.when.After(since) {
						after = append(after, c)
					}
				}
				if len(after) == 0 {
					continue
				}
				sym := touchedSymbols(repos, key, after, symbols, diffs, logSince)
				strong = strong || len(sym) > 0
				changes = append(changes, staleChange{file: key, latest: after[0], count: len(after), symbols: sym})
			}
		}
		if len(changes) == 0 {
			continue
		}
		sort.SliceStable(changes, func(i, j int) bool {
			if (len(changes[i].symbols) > 0) != (len(changes[j].symbols) > 0) {
				return len(changes[i].symbols) > 0
			}
			return changes[i].latest.when.After(changes[j].latest.when)
		})
		hits = append(hits, staleHit{rel: n.Rel, noteAt: at, changes: changes, strong: strong})
	}
	// Strong first, then oldest note first: the longer a note has lagged, the
	// likelier it is wrong.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].strong != hits[j].strong {
			return hits[i].strong
		}
		if !hits[i].noteAt.Equal(hits[j].noteAt) {
			return hits[i].noteAt.Before(hits[j].noteAt)
		}
		return hits[i].rel < hits[j].rel
	})
	return hits, nil
}

// resolveRef maps a note's file reference to tracked files, with recall's
// precision rules: a path matches by suffix, a bare name only when it is not
// generic, the note is not a catalog, and exactly one file carries that name.
// The CURRENT (ls-files) set is tried first so a deleted namesake from the
// history cannot make today's single file ambiguous; only when today's set has
// no match does the history change set answer (deleted/renamed paths).
func resolveRef(ref string, currentFiles []string, currentByBase map[string][]string,
	historyFiles []string, historyByBase map[string][]string, distinct int) []string {
	if strings.Contains(ref, "/") {
		if out := matchPathRef(ref, currentFiles); len(out) > 0 {
			if len(out) > staleMaxTargets {
				return nil
			}
			return out
		}
		out := matchPathRef(ref, historyFiles)
		if len(out) > staleMaxTargets {
			return nil
		}
		return out
	}
	if genericNames[ref] || distinct > recallCatalog {
		return nil
	}
	current := currentByBase[ref]
	if len(current) > 1 {
		return nil
	}
	if len(current) == 1 {
		return current
	}
	if history := historyByBase[ref]; len(history) == 1 {
		return history
	}
	return nil
}

func matchPathRef(ref string, files []string) []string {
	var out []string
	for _, key := range files {
		if key == ref || strings.HasSuffix(key, "/"+ref) {
			out = append(out, key)
		}
	}
	return out
}

// codeRepos are the git repositories inside the manifest boundary: the one the
// command runs in, plus the repositories directly below the boundary (yapit's
// umbrella holds yapit-server and yapit-client side by side). The memory repo
// is not code.
func codeRepos(ctx store.Context, repo string) ([]codeRepo, error) {
	boundary := ctx.ProjectDir()
	if boundary == "" {
		return nil, nil // a shared project with no checkout on this machine
	}
	mem, _ := filepath.Abs(ctx.MemoryPath)
	seen := map[string]bool{}
	var out []codeRepo
	add := func(dir string) {
		abs, err := filepath.Abs(filepath.FromSlash(dir))
		if err != nil || seen[strings.ToLower(abs)] || strings.EqualFold(abs, mem) {
			return
		}
		seen[strings.ToLower(abs)] = true
		out = append(out, codeRepo{name: filepath.Base(abs), dir: abs})
	}
	if top := git(repo, "rev-parse", "--show-toplevel"); top != "" && withinBoundary(top, boundary) {
		add(top)
	}
	// The umbrella itself, whatever the working directory. Run from inside the
	// memory (where `ctx close` usually runs) the toplevel above IS the memory
	// and is skipped, so the umbrella's tracked files (AGENTS.md) were never
	// seen and every note naming them was reported as a lost file
	// (measured on yapit 2026-10-28: 4 of 27 hits).
	if _, err := os.Stat(filepath.Join(boundary, ".git")); err == nil {
		add(boundary)
	}
	if entries, err := os.ReadDir(boundary); err == nil {
		for _, e := range entries {
			child := filepath.Join(boundary, e.Name())
			if _, err := os.Stat(filepath.Join(child, ".git")); e.IsDir() && err == nil {
				add(child)
			}
		}
	}
	for _, r := range out {
		if git(r.dir, "rev-parse", "--git-dir") == "" {
			return nil, errors.New("git deposu okunamadi: " + r.dir)
		}
	}
	return out, nil
}

// stalenessRepos are the code repositories a staleness check reads. An empty
// list means "no code here" only when git exists and neither the repo nor the
// boundary looks like a git checkout; otherwise the check did not run and
// silence would read as "nothing stale".
func stalenessRepos(ctx store.Context, repo string) ([]codeRepo, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git bulunamadi — staleness kontrolu yapilamadi")
	}
	repos, err := codeRepos(ctx, repo)
	if err != nil {
		return nil, err
	}
	if len(repos) > 0 {
		return repos, nil
	}
	boundary := ctx.ProjectDir()
	if boundary == "" {
		return nil, nil
	}
	_, dotGitErr := os.Stat(filepath.Join(boundary, ".git"))
	if dotGitErr == nil || insideGit(repo) || insideGit(boundary) {
		return nil, errors.New("kod deposu bulunamadi ama dizin bir git deposu icinde gorunuyor — staleness kontrolu yapilamadi")
	}
	return nil, nil
}

func insideGit(dir string) bool {
	return dir != "" && git(dir, "rev-parse", "--show-toplevel") != ""
}

// repoCommits reads one `git log --name-only` since a moment: file key → its
// commits, newest first. Merges are listed against their first parent with the
// merge time (a side-branch commit older than the note still changes the file
// when it merges), and --no-renames keeps the old path visible as a deletion.
func repoCommits(r codeRepo, since time.Time) map[string][]codeCommit {
	raw := git(r.dir, "-c", "core.quotepath=off", "log", "-m", "--first-parent", "--no-renames",
		"--since="+strconv.FormatInt(since.Unix(), 10),
		"--format=%x1e%h%x1f%ct%x1f%s", "--name-only")
	out := map[string][]codeCommit{}
	for _, block := range strings.Split(raw, "\x1e") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		head := strings.Split(lines[0], "\x1f")
		if len(head) != 3 {
			continue
		}
		unix, err := strconv.ParseInt(head[1], 10, 64)
		if err != nil {
			continue
		}
		c := codeCommit{hash: head[0], subject: head[2], when: time.Unix(unix, 0)}
		for _, f := range lines[1:] {
			if f = strings.TrimSpace(f); f != "" {
				key := strings.ToLower(r.name + "/" + f)
				out[key] = append(out[key], c)
			}
		}
	}
	return out
}

// noteTimes is each note's last change: its newest commit in the memory repo,
// NOW when it has uncommitted edits (it is being updated in this very session),
// the frontmatter `updated` date when git does not know it.
func noteTimes(memory string, notes []store.Note) map[string]time.Time {
	out := map[string]time.Time{}
	// The memory may be a folder of a larger repository, reached through a
	// link: git needs the real path, and only this folder's history counts.
	memory = brain.Physical(memory)
	raw := git(memory, "-c", "core.quotepath=off", "log", "--format=%x1e%ct", "--name-only", "--relative", "--", ".")
	for _, block := range strings.Split(raw, "\x1e") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		unix, err := strconv.ParseInt(strings.TrimSpace(lines[0]), 10, 64)
		if err != nil {
			continue
		}
		for _, f := range lines[1:] {
			f = strings.TrimSpace(f)
			if _, done := out[f]; f != "" && !done {
				out[f] = time.Unix(unix, 0) // log is newest first
			}
		}
	}
	// Not `status --porcelain`: git() trims the output, and the first line's
	// leading status blank goes with it.
	dirty := git(memory, "-c", "core.quotepath=off", "diff", "--name-only", "--relative", "HEAD", "--", ".") + "\n" +
		git(memory, "-c", "core.quotepath=off", "ls-files", "--others", "--exclude-standard")
	for _, f := range strings.Split(dirty, "\n") {
		if f = strings.TrimSpace(f); f != "" {
			out[f] = time.Now()
		}
	}
	result := map[string]time.Time{}
	for _, n := range notes {
		if t, ok := out[n.Rel]; ok {
			result[n.Rel] = t
		} else if t, err := time.ParseInLocation("2006-01-02", n.FrontMatter["updated"], time.Local); err == nil {
			result[n.Rel] = t
		}
	}
	return result
}

// symbolSpan / symbolToken: identifiers inside backticks. Only code-looking
// ones count — `_grup_oku`, `FIRMA_SORUN_GECIS`, `lastSyncedAt` — because a
// plain word (`settings`, `durum`) is on half the changed lines of any file.
var (
	symbolSpan  = regexp.MustCompile("`([^`\n]+)`")
	symbolToken = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{3,}`)
)

func codeLike(tok string) bool {
	if strings.Contains(tok, "_") {
		return strings.Trim(tok, "_") != ""
	}
	for i, r := range tok {
		if (i > 0 && r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return true // camelCase / PascalCase / ALLCAPS / digits
		}
	}
	return false
}

// noteSymbols lists the code identifiers a note's current text names.
func noteSymbols(body string) map[string]bool {
	out := map[string]bool{}
	for _, m := range symbolSpan.FindAllStringSubmatch(body, -1) {
		for _, tok := range symbolToken.FindAllString(m[1], -1) {
			if codeLike(tok) {
				out[tok] = true
			}
		}
	}
	return out
}

// touchedSymbols reports which of the note's symbols sit on lines the given
// commits removed or rewrote in that file. One `git log -p` per file, shared by notes.
func touchedSymbols(repos []codeRepo, key string, commits []codeCommit, symbols map[string]bool,
	cache map[string]map[string]map[string]bool, since time.Time) []string {
	if len(symbols) == 0 {
		return nil
	}
	perCommit, ok := cache[key]
	if !ok {
		perCommit = fileDiffTokens(repos, key, since)
		cache[key] = perCommit
	}
	hit := map[string]bool{}
	for _, c := range commits {
		for tok := range perCommit[c.hash] {
			if symbols[tok] {
				hit[tok] = true
			}
		}
	}
	var out []string
	for tok := range hit {
		out = append(out, tok)
	}
	sort.Strings(out)
	if len(out) > 3 {
		out = append(out[:3], "…")
	}
	return out
}

// fileDiffTokens: commit hash → identifier tokens on its removed lines for one
// file, over the same window the commit list was read for.
func fileDiffTokens(repos []codeRepo, key string, since time.Time) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, r := range repos {
		prefix := strings.ToLower(r.name) + "/"
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		// Pathspecs are case-sensitive even on Windows; the key is lower-cased.
		raw := git(r.dir, "-c", "core.quotepath=off", "log", "-m", "--first-parent", "--no-renames",
			"--since="+strconv.FormatInt(since.Unix(), 10),
			"--format=%x1e%h", "-p", "--unified=0", "--no-color",
			"--", ":(icase)"+key[len(prefix):])
		for _, block := range strings.Split(raw, "\x1e") {
			lines := strings.Split(block, "\n")
			hash := strings.TrimSpace(lines[0])
			if hash == "" {
				continue
			}
			toks := map[string]bool{}
			for _, l := range lines[1:] {
				// Only REMOVED lines (a modified line is a -/+ pair): a note goes
				// stale when what it names changes, not when a new caller of
				// `HTTPException` appears.
				if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
					for _, tok := range symbolToken.FindAllString(l, -1) {
						toks[tok] = true
					}
				}
			}
			out[hash] = toks
		}
	}
	return out
}

func printStale(env Env, ctx store.Context, hits []staleHit, window string, top int, weak bool) {
	var strong []staleHit
	for _, h := range hits {
		if h.strong {
			strong = append(strong, h)
		}
	}
	weakCount := len(hits) - len(strong)
	shownHits := strong
	if weak {
		shownHits = hits
	}
	if len(shownHits) == 0 {
		env.printf("✓ guclu bayat aday yok · %s (%d zayif: `ctx stale --weak`)\n", window, weakCount)
		return
	}
	env.printf("⚠ BAYAT OLABILIR — notun andigi kod nottan sonra degisti (%d guclu, %d zayif · %s):\n",
		len(strong), weakCount, window)
	for i, h := range shownHits {
		if top > 0 && i == top {
			env.printf("  … +%d not daha: `ctx stale`\n", len(shownHits)-top)
			break
		}
		shown := recallShownPath(ctx, h.rel)
		mark := "guclu"
		if !h.strong {
			mark = "zayif"
		}
		env.printf("- `%s` (not: %s · %s)\n", shown, h.noteAt.Format("2006-01-02 15:04"), mark)
		for j, c := range h.changes {
			if j == 2 {
				env.printf("    … +%d dosya\n", len(h.changes)-2)
				break
			}
			more := ""
			if c.count > 1 {
				more = " (+" + itoa(c.count-1) + " commit)"
			}
			sym := ""
			if len(c.symbols) > 0 {
				sym = " · degisen: " + strings.Join(c.symbols, ", ")
			}
			env.printf("    %s · %s %s %q%s%s\n", c.file, c.latest.hash,
				c.latest.when.Format("2006-01-02 15:04"), shorten(c.latest.subject, 60), more, sym)
		}
	}
	if !weak && weakCount > 0 {
		env.printf("  (%d zayif aday gizli — dosya degisti, notun andigi sembol degil: `ctx stale --weak`)\n", weakCount)
	}
	env.printf("Notu ac, iddia kodla hala uyusuyor mu bak; uyusmuyorsa ayni oturumda duzelt. " +
		"Yalniz rapor: tarih farki yanlislik kaniti degildir.\n")
}
