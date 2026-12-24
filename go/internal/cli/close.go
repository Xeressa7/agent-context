package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// THE STRUCTURAL CAPTURE DECISION. The problem it solves: writing to memory was
// purely voluntary until now — if the agent forgot, nothing happened. All three
// gaps found in the 2026-08-12 audit came from exactly that.
//
// Principle: THE JUDGEMENT IS THE AGENT'S, THE DISCIPLINE IS THE TOOL'S. This
// command never says "write this down" — that is a judgement call. It says
// "this session does not close before the decision is made".
//
//	ctx close --none ["gerekce"]        no durable finding — a VALID decision
//	ctx close --note <yol> [--note ...]  these notes were written
//	ctx close                          status + decision pending (exit 1)
//	ctx close --check                did the previous session decide? (for hooks)
//
// The decision lands in <memory>/sessions/capture-log.jsonl, and the Capture
// Decision Coverage metric falls out of that log for free.
const captureLog = "sessions/capture-log.jsonl"

// CloseOptions mirrors the Python `ctx close` flags.
type CloseOptions struct {
	Repo       string
	None       bool     // --none given
	NoneReason string   // its optional argument
	Notes      []string // --note, repeatable
	Check      bool     // --check
	// Layer picks the memory: "" = primary, "genel" = the global layer (a
	// personal finding closed from inside a project).
	Layer string
}

// captureRecord is written as one JSON line. Field ORDER matters: the Python
// implementation dumps a dict in insertion order, and the log is compared
// line-for-line, so a struct (ordered) is used instead of a map (sorted).
type captureRecord struct {
	Timestamp string   `json:"ts"`
	Repo      string   `json:"repo"`
	Head      string   `json:"head"`
	Dirty     int      `json:"kirli"`
	Decision  string   `json:"karar,omitempty"`
	Notes     []string `json:"notlar,omitempty"`
	Reason    string   `json:"gerekce,omitempty"`
}

func git(repo string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// repoState is one git repository's (HEAD, dirty count).
func repoState(dir string) (head string, dirty int) {
	head = git(dir, "rev-parse", "--short", "HEAD")
	for _, line := range strings.Split(git(dir, "status", "--porcelain"), "\n") {
		if strings.TrimSpace(line) != "" {
			dirty++
		}
	}
	return head, dirty
}

// workState collects the "real work happened here" signals. A dirty file means
// work was done.
//
// The BOUNDARY is the manifest's directory and the git search never crosses it.
// Measured 2026-08-13: the `yapit/` umbrella is not a git repo, so
// `rev-parse --show-toplevel` climbed up and took the user's HOME DIRECTORY for
// the project — "repo: onur5 · HEAD: ? · degisik dosya: 63". Records landed
// under that same name, so `--check` answered "current" every time: the gate
// that carries the whole discipline was CLOSED exactly where sessions start.
//
// When the umbrella is not a repo, the repositories beneath it are AGGREGATED,
// so the gate also works in a multi-repo layout. The HEAD fingerprint is built
// from their heads, so a commit in any one of them re-arms the gate.
//
// The memory repository is not work: its own uncommitted notes are what a
// capture decision PRODUCES, so counting them re-armed the gate right after
// every close (measured 2026-11-25 on a $HOME memory: 8 of 9 "dirty" files were
// the memory's own). Same rule as codeRepos.
func workState(repo, boundary, memory string) (name, head string, dirty int) {
	top := git(repo, "rev-parse", "--show-toplevel")
	if top != "" && withinBoundary(top, boundary) {
		head, dirty = repoState(top)
		return path.Base(filepath.ToSlash(top)), head, dirty
	}
	if boundary == "" {
		return path.Base(filepath.ToSlash(repo)), "", 0
	}

	entries, err := os.ReadDir(boundary)
	if err != nil {
		return filepath.Base(boundary), "", 0
	}
	var parts []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		child := filepath.Join(boundary, e.Name())
		if _, err := os.Stat(filepath.Join(child, ".git")); err != nil || sameDir(child, memory) {
			continue
		}
		childHead, childDirty := repoState(child)
		if childHead == "" {
			childHead = "?"
		}
		parts = append(parts, e.Name()+"@"+childHead)
		dirty += childDirty
	}
	return filepath.Base(boundary), strings.Join(parts, ","), dirty
}

// sameDir compares two directories after making them absolute; an empty side
// never matches.
func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	x, err1 := filepath.Abs(a)
	y, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && strings.EqualFold(x, y)
}

// withinBoundary reports whether a git top level lies at or below the manifest
// directory. An empty boundary disables the check.
func withinBoundary(top, boundary string) bool {
	if boundary == "" {
		return true
	}
	a, err1 := filepath.Abs(filepath.FromSlash(top))
	b, err2 := filepath.Abs(boundary)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(b, a)
	if err != nil {
		return false
	}
	return rel == "." || !strings.HasPrefix(rel, "..")
}

func readCaptureLog(memory string) []captureRecord {
	raw, err := os.ReadFile(filepath.Join(memory, filepath.FromSlash(captureLog)))
	if err != nil {
		return nil
	}
	var records []captureRecord
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var r captureRecord
		if json.Unmarshal([]byte(line), &r) != nil {
			continue // a corrupt line must not take the whole log down
		}
		records = append(records, r)
	}
	return records
}

// Close records the session's capture decision.
func Close(env Env, opts CloseOptions) int {
	// The layer follows the note: a note under the global memory closes in the
	// global layer, wherever the session runs. A second close flavour the agent
	// must remember (`--layer genel`) is a step it will get wrong.
	if opts.Layer == "" {
		if g, ok := store.GlobalContext(); ok {
			for _, n := range opts.Notes {
				if p, err := filepath.Abs(store.ExpandHome(filepath.FromSlash(n))); err == nil &&
					filepath.IsAbs(store.ExpandHome(filepath.FromSlash(n))) &&
					strings.HasPrefix(strings.ToLower(p), strings.ToLower(g.MemoryPath)+string(filepath.Separator)) {
					opts.Layer = store.LayerGlobal
					break
				}
			}
		}
	}
	ctx, err := store.LoadLayer(opts.Repo, opts.Layer)
	if err != nil {
		env.printf("HATA: %s.\n", err) // stdout — bkz. search.go
		return 2
	}
	repo := opts.Repo
	if repo == "" {
		if wd, err := os.Getwd(); err == nil {
			repo = wd
		}
	}
	records := readCaptureLog(ctx.MemoryPath)

	// A personal memory has no code: there is no HEAD to fingerprint and no
	// dirtiness that means "work happened". Run from $HOME, workState summed
	// every repo under it (.nvm, .oh-my-zsh, the tool itself) and re-armed the
	// gate on every session start (measured 2026-11-25). The decision is still
	// recorded; it just is not gated on code state.
	var name, head string
	var dirty int
	if ctx.Personal {
		name = ctx.Data.Str("project")
	} else {
		// Sinir: manifest dizini — git aramasi projeden disari cikamaz.
		name, head, dirty = workState(repo, filepath.Dir(ctx.ManifestPath), ctx.MemoryPath)
	}

	if opts.Check && ctx.Personal {
		env.printf("✓ kisisel katman: kod durumu kapisi yok\n")
		return 0
	}
	if opts.Check {
		var last *captureRecord
		if len(records) > 0 {
			last = &records[len(records)-1]
		}
		if dirty > 0 && (last == nil || last.Head != head || last.Repo != name || last.Dirty != dirty) {
			env.printf("⚠ %s: %d degisik dosya var, bu HEAD icin capture karari YOK.\n"+
				"  `ctx close --none \"...\"` ya da `ctx close --note <yol>` ile kapat.\n",
				name, dirty)
			return 1
		}
		env.printf("✓ capture karari guncel\n")
		return 0
	}

	// Report-only, and before the record lands: the window is "since the
	// previous decision", i.e. this session's commits.
	staleWarn := func() {
		if ctx.Personal {
			return // no code to go stale against
		}
		if hits, err := StaleNotes(ctx, repo, sessionStart(ctx.MemoryPath)); err == nil && len(hits) > 0 {
			env.printf("\n")
			printStale(env, ctx, hits, "bu oturum", staleShowTop, false)
		}
		// Layer 2 is state, not window: the same lost names show until the note
		// is fixed, so only a short list is printed.
		if hits, err := LostSymbols(ctx, repo); err == nil && len(hits) > 0 {
			env.printf("\n")
			printLost(env, ctx, hits, lostShowTop)
		}
	}

	if !opts.None && len(opts.Notes) == 0 {
		staleWarn()
		shownHead := head
		if shownHead == "" {
			shownHead = "?"
		}
		env.printf("repo: %s · HEAD: %s · degisik dosya: %d\n", name, shownHead, dirty)
		if len(records) > 0 {
			last := records[len(records)-1]
			env.printf("son karar: %s · %s\n", orQuestion(last.Timestamp), orQuestion(last.Decision))
		}
		if line := pendingBacklogLine(ctx.MemoryPath, time.Time{}); line != "" {
			env.printf("⚠ %s\n", line)
		}
		env.printf("\nKARAR BEKLENIYOR — bu oturumda kalici bir bulgu var mi?\n")
		env.printf("  yok  : ctx close --none \"gerekce\"\n")
		env.printf("  var  : ctx close --note pitfalls/ornek.md [--note ...]\n")
		env.printf("\n'Durable bulgu yok' GECERLI bir karardir; karar VERMEMEK gecersizdir.\n")
		return 1
	}

	record := captureRecord{
		Timestamp: time.Now().Format("2006-01-02T15:04:05"),
		Repo:      name,
		Head:      head,
		Dirty:     dirty,
	}
	if len(opts.Notes) > 0 {
		notes := make([]string, 0, len(opts.Notes))
		var missing []string
		for _, n := range opts.Notes {
			rel, ok := memoryRelNote(ctx.MemoryPath, n)
			if !ok {
				missing = append(missing, n)
				continue
			}
			notes = append(notes, rel)
		}
		if len(missing) > 0 {
			env.printf("HATA: hafizada bulunmayan not(lar): %s\n", strings.Join(missing, ", "))
			return 2
		}
		opts.Notes = notes
		record.Decision = "captured"
		record.Notes = opts.Notes
	} else {
		record.Decision = "none"
		if opts.NoneReason != "" {
			record.Reason = opts.NoneReason
		}
	}

	staleWarn()
	var refreshErr error
	if record.Decision == "captured" {
		// A new note means the always-loaded map is STALE. Leaving that to a
		// separate discipline is exactly what this system once got wrong: the
		// tool with a hook (Claude Code) renders the map live, but Codex and
		// Cursor read it from the file and would never see the new note.
		// Refreshing it is part of closing — and it runs BEFORE the record is
		// written: a refresh edits a consumer's AGENTS.md, which changes the
		// dirty count the record fingerprints.
		refreshErr = refreshIndex(env, ctx)
		if !ctx.Personal {
			name, head, dirty = workState(repo, filepath.Dir(ctx.ManifestPath), ctx.MemoryPath)
			record.Repo = name
			record.Head = head
			record.Dirty = dirty
		}
	}
	if err := appendRecord(ctx.MemoryPath, record); err != nil {
		env.errorf("HATA: capture log yazilamadi: %s\n", err)
		return 2
	}

	if record.Decision == "captured" {
		env.printf("✓ capture karari kaydedildi: %d not (%s)\n",
			len(opts.Notes), strings.Join(opts.Notes, ", "))
	} else {
		env.printf("✓ capture karari kaydedildi: durable bulgu yok\n")
	}

	records = readCaptureLog(ctx.MemoryPath)
	closed := 0
	for _, r := range records {
		if r.Decision == "none" || r.Decision == "captured" {
			closed++
		}
	}
	if len(records) > 0 {
		env.printf("  Capture Decision Coverage: %d/%d oturum kararla kapandi\n",
			closed, len(records))
	}
	// The coverage above counts decisions only; a session that ended without one
	// leaves a digest instead, so the backlog is the uncovered part.
	if line := pendingBacklogLine(ctx.MemoryPath, time.Time{}); line != "" {
		env.printf("  ⚠ %s\n", line)
	}
	if refreshErr != nil {
		return 1
	}
	return 0
}

// memoryRelNote accepts a note as the map shows it — `~/.memory/facts/x.md`
// for the global layer — as well as memory-relative, and returns it relative to
// the memory root with slashes. A note path may never leave the root: a
// relative `..` escape, a symlink whose resolved target is outside, a
// directory and a missing file are all rejected.
func memoryRelNote(memory, note string) (string, bool) {
	root, err := filepath.Abs(memory)
	if err != nil {
		return "", false
	}
	p := store.ExpandHome(filepath.FromSlash(note))
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || !insideRoot(rel) {
		return "", false
	}
	// Kökün altındaki HER bileşen symlink olamaz: store.WalkNotes symlink
	// girdilerini atlar, dolayısıyla böyle bir dosya kayıtlı bir not değildir
	// (haritada/aramada bulunmaz). Kökün kendisi symlink olabilir — WalkNotes
	// kökü EvalSymlinks ile çözer — bu yüzden denetim kökün altından başlar.
	cur := root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return "", false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return "", false
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return "", false
		}
	}
	// Symlink çözümü de kök içinde kalmalı: içerideki bağ dışarıyı göstermesin.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	rrel, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || !insideRoot(rrel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// insideRoot reports whether a memory-relative path names something inside the
// root rather than the root itself or a `..` escape.
func insideRoot(rel string) bool {
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func appendRecord(memory string, record captureRecord) error {
	logPath := filepath.Join(memory, filepath.FromSlash(captureLog))
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	line, err := encodeRecord(record)
	if err != nil {
		return err
	}

	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

// encodeRecord serialises one log line.
//
// Written by hand instead of with json.Marshal for ONE reason: both
// implementations append to the same file, and Python's json.dumps puts a space
// after every ':' and ',' while Go's encoder is compact. Two spellings of the
// same record in one log is a difference a reader would have to think about —
// and the whole point of this port is that there is nothing to think about.
// Key order is the Python dict's insertion order.
func encodeRecord(r captureRecord) (string, error) {
	var parts []string
	add := func(key string, value any) error {
		encoded, err := jsonValue(value)
		if err != nil {
			return err
		}
		parts = append(parts, `"`+key+`": `+encoded)
		return nil
	}
	for _, field := range []struct {
		key   string
		value any
		skip  bool
	}{
		{key: "ts", value: r.Timestamp},
		{key: "repo", value: r.Repo},
		{key: "head", value: r.Head},
		{key: "kirli", value: r.Dirty},
		{key: "karar", value: r.Decision, skip: r.Decision == ""},
		{key: "notlar", value: r.Notes, skip: len(r.Notes) == 0},
		{key: "gerekce", value: r.Reason, skip: r.Reason == ""},
	} {
		if field.skip {
			continue
		}
		if err := add(field.key, field.value); err != nil {
			return "", err
		}
	}
	return "{" + strings.Join(parts, ", ") + "}\n", nil
}

// jsonValue encodes a single value, spacing lists the way Python does.
func jsonValue(value any) (string, error) {
	if list, ok := value.([]string); ok {
		items := make([]string, 0, len(list))
		for _, item := range list {
			encoded, err := jsonValue(item)
			if err != nil {
				return "", err
			}
			items = append(items, encoded)
		}
		return "[" + strings.Join(items, ", ") + "]", nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // Python's ensure_ascii=False leaves text as written
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// refreshIndex refreshes EVERY consumer's map, not just this repo's.
//
// A new note makes all of their blocks stale at the same moment, and the repo
// you happened to run `ctx close` from is not special. Refreshing only the
// current one is what let two repos sit nine days behind.
func refreshIndex(env Env, ctx store.Context) error {
	var errs []error
	report := func(target string, err error) {
		if err == nil {
			return
		}
		env.printf("! %s · harita tazelenemedi: %s\n", shortTarget(target), err)
		errs = append(errs, err)
	}
	manifests, manifestProblems := consumerManifests(ctx)
	for _, line := range manifestProblems {
		env.printf("%s\n", line)
		errs = append(errs, errors.New(line))
	}
	for _, manifestPath := range manifests {
		other, err := consumerContext(manifestPath)
		if err != nil {
			report(manifestPath, err)
			continue
		}
		body, err := IndexBody(other, false)
		if err != nil {
			report(manifestPath, err)
			continue
		}
		for _, target := range IndexTargets(other) {
			// A missing target directory is NOT a silent skip: there is nowhere
			// to write the map, and Close must not report success while the
			// consumer's map stays stale. Avoid creating the lock directory.
			if info, err := os.Stat(filepath.Dir(target)); err != nil {
				report(target, fmt.Errorf("hedef dizin okunamadi: %w", err))
				continue
			} else if !info.IsDir() {
				report(target, fmt.Errorf("hedef dizin degil: %s", filepath.Dir(target)))
				continue
			}
			err := withFlushLock(writeLockDir(target), func() error {
				raw, err := os.ReadFile(target)
				if err != nil {
					if !errors.Is(err, os.ErrNotExist) {
						return err
					}
					// Lstat distinguishes a genuinely missing file from a
					// dangling symlink (ReadFile also reports ENOENT for that).
					if info, lerr := os.Lstat(target); lerr == nil {
						if info.Mode()&os.ModeSymlink != 0 {
							return fmt.Errorf("hedef symlink okunamadi: %w", err)
						}
						return err
					} else if !errors.Is(lerr, os.ErrNotExist) {
						return lerr
					}
					if !generatedTarget(other, target, err) {
						return nil // optional target that simply does not exist
					}
					if err := writeGenerated(other, target, body); err != nil {
						return err
					}
					env.printf("  ↻ %s · hafiza haritasi uretildi\n", shortTarget(target))
					return nil
				}
				text := string(raw)
				updated, ok := replaceBlock(text, body)
				if !ok || updated == text {
					return nil
				}
				if err := writeFileAtomic(target, []byte(updated)); err != nil {
					return err
				}
				env.printf("  ↻ %s · hafiza haritasi tazelendi\n", shortTarget(target))
				return nil
			})
			report(target, err)
		}
	}
	return errors.Join(errs...)
}

func orQuestion(s string) string {
	if s == "" {
		return "?"
	}
	return s
}
