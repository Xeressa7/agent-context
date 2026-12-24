package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/core"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// LOST SYMBOL: layer 2 of staleness detection. Layer 1 (stale.go) asks "did the
// file the note names change?"; this one asks the opposite, state-based
// question: "does the identifier the note names still exist in the code?".
// It catches what layer 1 cannot — a rename or move that never touched the
// file the note points at — and it needs no date at all.
//
// A note's CURRENT text names code in backticks (`_grup_oku`, `OturumGecersizError`,
// `tests/test_x.py`). If such a name occurs nowhere in the tracked files of the
// code repositories, the note is a candidate. REPORT-ONLY, like layer 1.
//
// Precision comes from what is NOT looked at, because prose in backticks is
// everywhere (yapit, 2026-10-28: 9710 distinct spans over 266 notes — commands,
// SQL, error text, URLs, library calls):
//   - only spans shaped like one identifier chain (`a.b_c`, `Foo::bar`, `fn()`),
//     never commands or expressions with spaces and operators;
//   - only code-looking tokens (snake_case, camelCase, ALLCAPS), 5+ characters,
//     never a hex hash;
//   - a line that says the name is gone on purpose ("kaldırıldı", "artık yok",
//     "yerine …") is the note documenting the removal, not a stale claim;
//   - a file reference counts only when git history says the file DID exist and
//     was deleted/renamed — a path that never was tracked is a server path, a
//     generated file or another repository, not a lost file.
//
// What it cannot see: a symbol that exists but means something else now, and a
// name that survives only in a comment or string. A flag means "look".

const (
	lostMinLen  = 5
	lostShowTop = 5
	// lostMaxFile: bigger tracked files are data (dumps, fixtures), not code.
	lostMaxFile = 2 << 20
)

// lostHit is one note naming code that no longer exists.
type lostHit struct {
	rel     string
	noteAt  time.Time
	symbols []string // identifiers missing from the code
	files   []string // referenced files that were deleted/renamed
	// removal: the note is ABOUT a removal ("söküm", "silerken"), so naming
	// deleted code is its job. Listed after the others.
	removal bool
}

// A span is symbol material only when it is a single identifier chain,
// optionally called: `foo`, `a.b`, `Mod::Fn`, `fn(x, y)`, `Class.method()`.
var (
	lostChain   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:(?:\.|::|:)[A-Za-z_][A-Za-z0-9_]*)*(?:\([^()]*\))?$`)
	lostRemoval = regexp.MustCompile(`s[oö]k[uü]m|kald[ıi]r[ıi]l|silerken|silinen|silme|sildik|[oö]l[uü] kod|olu-kod|removal|removed|retire`)
	// lostListItem: a list item starts a new claim; it is not a wrapped line.
	lostListItem = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s`)
	lostHex      = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	// lostGone: the line itself says the name is removed/obsolete/forbidden.
	lostGone = regexp.MustCompile(`(?:^|[^\p{L}])(?:kaldırıl|kaldiril|silin|silind|silinm|silmek|artık|artik|eskiden|yerine|geri çek|sökül|söktü|o dönem|eski (?:yol|ad|hal|kod)|ölü|kalkt|gitti|emekli|terk edil|düşürül|önceden|taşındı|tasindi|yeniden adlandır|yok|yoktur|kullanma|yasak|deprecated|removed|deleted|renamed|no longer|obsolete)`)
)

// lostCandidates lists the identifier tokens and file references a note's
// current text names, with the per-line "gone on purpose" exemption applied.
func lostCandidates(current string) (symbols map[string]bool, files []string) {
	symbols = map[string]bool{}
	seenFile := map[string]bool{}
	lines := strings.Split(current, "\n")
	for i, line := range lines {
		gone := lostGoneAround(lines, i)
		for _, m := range symbolSpan.FindAllStringSubmatch(line, -1) {
			span := strings.TrimSpace(m[1])
			if strings.HasPrefix(strings.ToLower(span), "legacy:") {
				continue // the frozen repository is not a code root
			}
			if gone {
				continue
			}
			// `tests/x.py::test_a` / `::test_a`: the part after `::` is a symbol.
			parts := strings.Split(span, "::")
			if len(parts) > 1 {
				for _, p := range parts[1:] {
					lostAdd(symbols, p)
				}
				span = parts[0]
			}
			if span == "" {
				continue
			}
			if ref := fileRefs("`" + span + "`"); len(ref) == 1 && lostIsFile(ref[0]) {
				if !seenFile[ref[0]] {
					seenFile[ref[0]] = true
					files = append(files, ref[0])
				}
				continue
			}
			lostAdd(symbols, span)
		}
	}
	return symbols, files
}

// lostCodeExt: an extension that makes `Foo.bar` a file rather than a member.
var lostCodeExt = map[string]bool{
	"py": true, "ts": true, "tsx": true, "js": true, "jsx": true, "cjs": true, "mjs": true,
	"go": true, "rs": true, "java": true, "kt": true, "kts": true, "c": true, "h": true,
	"cc": true, "cpp": true, "hpp": true, "cs": true, "rb": true, "php": true,
	"swift": true, "lua": true, "ex": true, "exs": true, "vue": true, "svelte": true,
	"json": true, "yaml": true, "yml": true, "sql": true, "css": true, "html": true,
	"bat": true, "sh": true, "ps1": true, "toml": true, "ini": true, "cfg": true,
	"vbs": true, "xml": true, "txt": true, "md": true, "env": true,
}

func lostIsFile(ref string) bool {
	return strings.Contains(ref, "/") || lostCodeExt[ref[strings.LastIndex(ref, ".")+1:]]
}

// lostGoneAround: does line i, or (prose only) the line before/after it in the
// same paragraph, say the name is gone? A sentence wraps: yapit's
// `gosterim-sozlesmesi` lists six dead components on one line and says
// "artık repoda yoklar" on the next. A table row is judged alone, or one
// "removed" row would excuse the whole table.
func lostGoneAround(lines []string, i int) bool {
	says := func(j int) bool {
		// Words, not names: `yoktu.py` must not excuse its own line.
		return j >= 0 && j < len(lines) && lostGone.MatchString(strings.ToLower(symbolSpan.ReplaceAllString(lines[j], " ")))
	}
	if says(i) {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
		return false
	}
	prose := func(j int) bool {
		t := strings.TrimSpace(lines[j])
		return t != "" && !strings.HasPrefix(t, "|") && !strings.HasPrefix(t, "#") && !lostListItem.MatchString(t)
	}
	return (i > 0 && prose(i-1) && says(i-1)) || (i+1 < len(lines) && prose(i+1) && says(i+1))
}

func lostAdd(out map[string]bool, span string) {
	span = strings.TrimSpace(span)
	if !lostChain.MatchString(span) {
		return
	}
	if i := strings.Index(span, "("); i >= 0 {
		span = span[:i]
	}
	for _, tok := range symbolToken.FindAllString(span, -1) {
		if len(tok) >= lostMinLen && codeLike(tok) && !lostHex.MatchString(tok) {
			out[tok] = true
		}
	}
}

// LostSymbols returns the notes whose current text names a code identifier or
// file that is gone from every code repository.
func LostSymbols(ctx store.Context, repo string) ([]lostHit, error) {
	all, err := stalenessRepos(ctx, repo)
	if err != nil {
		return nil, err
	}
	repos := lostRepos(all, ctx)
	if len(repos) == 0 {
		return nil, nil
	}
	notes, err := store.LoadNotes(ctx.MemoryPath)
	if err != nil {
		return nil, err
	}
	noteAt := noteTimes(ctx.MemoryPath, notes)
	scope := store.RepoScope(ctx.Data)

	type noteRefs struct {
		note    store.Note
		symbols map[string]bool
		files   []string
	}
	var refs []noteRefs
	want := map[string]bool{}
	for _, n := range notes {
		// tasks/ and sessions/ are state, not claims about code: they name
		// symbols that do not exist YET.
		if strings.HasPrefix(n.Rel, "tasks/") || strings.HasPrefix(n.Rel, "sessions/") ||
			!core.Visible(n.FrontMatter, scope, false) {
			continue
		}
		syms, files := lostCandidates(core.CurrentBody(n.Body))
		if len(syms) == 0 && len(files) == 0 {
			continue
		}
		refs = append(refs, noteRefs{n, syms, files})
		for tok := range syms {
			want[tok] = true
		}
	}
	if len(refs) == 0 {
		return nil, nil
	}

	present := presentTokens(repos, want)
	live, deleted := trackedAndDeleted(all)
	// Only a name that EXISTED in the code and is gone now is a lost symbol.
	// A name that never was there (a remote API's field, a Windows call, a
	// typo, a planned function) is not stale, it is somebody else's.
	missing := map[string]bool{}
	for tok := range want {
		if !present[tok] {
			missing[tok] = true
		}
	}
	existed, historyOK := historyTokens(repos, missing)

	var hits []lostHit
	for _, r := range refs {
		var syms, files []string
		for tok := range r.symbols {
			if missing[tok] && (existed[tok] || !historyOK) {
				syms = append(syms, tok)
			}
		}
		for _, f := range r.files {
			if fileLost(f, live, deleted) {
				files = append(files, f)
			}
		}
		if len(syms) == 0 && len(files) == 0 {
			continue
		}
		sort.Strings(syms)
		sort.Strings(files)
		hits = append(hits, lostHit{rel: r.note.Rel, noteAt: noteAt[r.note.Rel], symbols: syms, files: files,
			removal: lostRemoval.MatchString(strings.ToLower(r.note.FrontMatter["title"] + " " + r.note.FrontMatter["description"] + " " + r.note.Rel))})
	}
	// Notes that are not about a removal first, then most missing names: a note
	// that lost many is the likeliest rewrite.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].removal != hits[j].removal {
			return !hits[i].removal
		}
		a, b := len(hits[i].symbols)+len(hits[i].files), len(hits[j].symbols)+len(hits[j].files)
		if a != b {
			return a > b
		}
		return hits[i].rel < hits[j].rel
	})
	return hits, nil
}

// lostRepos are the code repositories layer 2 searches. In an umbrella (the
// manifest directory holds the code repositories side by side) the umbrella's
// own repository is not code: it tracks reports and agent files that quote the
// very names being checked. (Its FILES still count as existing: `AGENTS.md`.)
func lostRepos(repos []codeRepo, ctx store.Context) []codeRepo {
	if len(repos) < 2 {
		return repos
	}
	boundary, err := filepath.Abs(filepath.Dir(ctx.ManifestPath))
	if err != nil {
		return repos
	}
	var out []codeRepo
	for _, r := range repos {
		if !strings.EqualFold(r.dir, boundary) {
			out = append(out, r)
		}
	}
	return out
}

// lostHistoryPaths: where git history is searched for a name that used to
// exist. Code and config only — a docx fixture or a lock file is not code, and
// without the pathspec a pickaxe over yapit-server ran past two minutes
// (textconv on binary templates); with it, under two seconds.
var lostHistoryPaths = []string{"*.py", "*.js", "*.jsx", "*.ts", "*.tsx", "*.cjs", "*.mjs", "*.sql",
	"*.go", "*.rs", "*.java", "*.kt", "*.kts", "*.c", "*.h", "*.cc", "*.cpp", "*.hpp", "*.cs",
	"*.rb", "*.php", "*.swift", "*.lua", "*.ex", "*.exs", "*.vue", "*.svelte",
	"*.bat", "*.sh", "*.ps1", "*.html", "*.css", "*.yaml", "*.yml", "*.toml", "*.cfg", "*.ini", "*.vbs"}

const (
	lostRegexChunk   = 6000 // chars of alternation per git call (Windows command line ~32K)
	lostHistoryLimit = 90 * time.Second
)

// historyTokens reports which of the missing names appear in any commit's patch
// of a code file: they existed once. ok=false when git could not answer in
// time; the caller then stops filtering rather than hiding candidates.
func historyTokens(repos []codeRepo, missing map[string]bool) (existed map[string]bool, ok bool) {
	existed = map[string]bool{}
	if len(missing) == 0 {
		return existed, true
	}
	names := make([]string, 0, len(missing))
	for tok := range missing {
		names = append(names, tok)
	}
	sort.Strings(names)
	var chunks []string
	var cur []string
	size := 0
	for _, n := range names {
		if size+len(n)+1 > lostRegexChunk && len(cur) > 0 {
			chunks = append(chunks, strings.Join(cur, "|"))
			cur, size = nil, 0
		}
		cur = append(cur, n)
		size += len(n) + 1
	}
	chunks = append(chunks, strings.Join(cur, "|"))

	// One goroutine per repository: git is the bottleneck, not the CPU.
	deadline := time.Now().Add(lostHistoryLimit)
	var mu sync.Mutex
	var wg sync.WaitGroup
	ok = true
	for _, r := range repos {
		wg.Add(1)
		go func(r codeRepo) {
			defer wg.Done()
			for _, re := range chunks {
				c, cancel := context.WithDeadline(context.Background(), deadline)
				args := append([]string{"-C", r.dir, "-c", "core.quotepath=off", "log", "-m", "--no-renames",
					"--no-textconv", "--no-color", "-U0", "-p", "--format=", "-G" + re, "--"}, lostHistoryPaths...)
				cmd := exec.CommandContext(c, "git", args...)
				var out bytes.Buffer
				cmd.Stdout = &out
				err := cmd.Run()
				cancel()
				mu.Lock()
				if err != nil {
					ok = false
					mu.Unlock()
					return
				}
				scanTokens(out.Bytes(), func(tok string) {
					if missing[tok] {
						existed[tok] = true
					}
				})
				mu.Unlock()
			}
		}(r)
	}
	wg.Wait()
	return existed, ok
}

// lostSkipExt: tracked but not code or text we can search.
var lostSkipExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".ico": true, ".webp": true, ".svg": true,
	".pdf": true, ".docx": true, ".xlsx": true, ".doc": true, ".xls": true, ".zip": true, ".gz": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".map": true, ".lock": true,
	".md": true, // documentation survives its code; a name only the docs keep is gone
}

// presentTokens reads every tracked text file once and reports which of the
// wanted identifiers occur in it as a WHOLE token (`foo` does not count as
// present because `foo_v2` exists: that is exactly a rename).
func presentTokens(repos []codeRepo, want map[string]bool) map[string]bool {
	present := map[string]bool{}
	mark := func(tok string) {
		if want[tok] {
			present[tok] = true
		}
	}
	for _, r := range repos {
		realRoot, err := filepath.EvalSymlinks(r.dir)
		if err != nil {
			realRoot = r.dir
		}
		for _, f := range strings.Split(git(r.dir, "-c", "core.quotepath=off", "ls-files"), "\n") {
			f = strings.TrimSpace(f)
			// A module is named by its FILE (`test_proje_kontrol`), not only by
			// text inside files.
			scanTokens([]byte(f), mark)
			if f == "" || lostSkipExt[strings.ToLower(filepath.Ext(f))] ||
				strings.HasSuffix(f, "package-lock.json") {
				continue
			}
			path := filepath.Join(r.dir, filepath.FromSlash(f))
			// Resolve symlinks on the WHOLE path: an intermediate directory
			// symlink can point outside the repo while Lstat on the final
			// component still sees a regular file. Only paths that stay inside
			// the real repo root are read.
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				continue
			}
			rel, err := filepath.Rel(realRoot, real)
			if err != nil || rel == "." || rel == ".." ||
				strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				continue
			}
			// Lstat: a symlink, FIFO or device is not a file whose text lives
			// in this repository (following one can leak outside or block).
			st, err := os.Lstat(real)
			if err != nil || !st.Mode().IsRegular() || st.Size() > lostMaxFile {
				continue
			}
			data, err := os.ReadFile(real)
			if err != nil {
				continue
			}
			head := data
			if len(head) > 8000 {
				head = head[:8000]
			}
			if bytes.IndexByte(head, 0) >= 0 {
				continue // binary
			}
			scanTokens(data, mark)
		}
	}
	return present
}

// scanTokens calls fn for every identifier-shaped token in data.
func scanTokens(data []byte, fn func(string)) {
	isID := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	for i := 0; i < len(data); {
		if !isID(data[i]) {
			i++
			continue
		}
		j := i
		for j < len(data) && isID(data[j]) {
			j++
		}
		if j-i >= lostMinLen {
			fn(string(data[i:j]))
		}
		i = j
	}
}

// trackedAndDeleted: lower-cased paths ("repo/path") of tracked files, and the
// paths git history knows were deleted or renamed away (no rename detection, so
// a move shows as delete + add).
func trackedAndDeleted(repos []codeRepo) (live, deleted []string) {
	for _, r := range repos {
		prefix := strings.ToLower(r.name) + "/"
		for _, f := range strings.Split(git(r.dir, "-c", "core.quotepath=off", "ls-files"), "\n") {
			if f = strings.TrimSpace(f); f != "" {
				live = append(live, prefix+strings.ToLower(f))
			}
		}
		for _, f := range strings.Split(git(r.dir, "-c", "core.quotepath=off", "log", "--no-renames",
			"--diff-filter=D", "--name-only", "--format="), "\n") {
			if f = strings.TrimSpace(f); f != "" {
				deleted = append(deleted, prefix+strings.ToLower(f))
			}
		}
	}
	return live, deleted
}

// fileLost: no tracked file answers to the reference, but a deleted one did.
// A path matches by suffix, a bare name by its base name.
func fileLost(ref string, live, deleted []string) bool {
	match := func(key string) bool {
		if strings.Contains(ref, "/") {
			return key == ref || strings.HasSuffix(key, "/"+ref)
		}
		return key[strings.LastIndex(key, "/")+1:] == ref
	}
	for _, k := range live {
		if match(k) {
			return false
		}
	}
	for _, k := range deleted {
		if match(k) {
			return true
		}
	}
	return false
}

func printLost(env Env, ctx store.Context, hits []lostHit, top int) {
	if len(hits) == 0 {
		env.printf("✓ kayip sembol adayi yok (notun andigi tanimlayici kodda duruyor)\n")
		return
	}
	env.printf("⚠ KAYIP SEMBOL — notun andigi tanimlayici/dosya kodda artik yok (%d not):\n", len(hits))
	base := filepath.Dir(ctx.ManifestPath)
	for i, h := range hits {
		if top > 0 && i == top {
			env.printf("  … +%d not daha: `ctx stale`\n", len(hits)-top)
			break
		}
		shown := filepath.Join(ctx.MemoryPath, filepath.FromSlash(h.rel))
		if rel, err := filepath.Rel(base, shown); err == nil {
			shown = rel
		}
		mark := ""
		if h.removal {
			mark = " (kaldirma/sokum notu: kasitli olabilir)"
		}
		env.printf("- `%s`%s\n", filepath.ToSlash(shown), mark)
		if len(h.symbols) > 0 {
			env.printf("    sembol: %s\n", joinMax(h.symbols, 4))
		}
		if len(h.files) > 0 {
			env.printf("    silinmis dosya: %s\n", joinMax(h.files, 3))
		}
	}
	env.printf("Notu ac; ad degistiyse nottaki adi duzelt, kasitli degilse iddiayi kodla karsilastir. " +
		"Yalniz rapor: ad kodda gecmiyor demek yanlis demek degildir.\n")
}

func joinMax(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:max], ", ") + ", … (+" + itoa(len(items)-max) + ")"
}
