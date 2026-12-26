package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// Session close as a MECHANISM, not a discipline.
//
// The model no longer has to remember to write anything: the close hook reads
// the transcript and drops a raw digest under `sessions/.pending/`. The NEXT
// session's capture-check surfaces it, and the lead agent — with its full
// attention available — turns it into a note.
//
// Why NO model call here: a close hook has to return in under a second on every
// tool. Spawning `claude -p` in the background (a) burns quota, (b) re-triggers
// this same vault's hooks and recurses, (c) has no equivalent on another
// provider (Codex/Hermes). A raw digest is free and deterministic.
//
// PII: a transcript can carry real names and addresses. `.pending/` is
// gitignored and machine-local; it is never committed to the memory repo.

const (
	flushDir          = "sessions/.pending"
	flushTurnCap      = 40
	flushCharCap      = 12000
	flushMinTurns     = 2
	flushRecursionEnv = "CTX_HOOK_ICINDE"
	// A hook payload is a small JSON envelope; reading more than this would
	// let a runaway producer block the session close.
	flushStdinCap = 4 << 20
	// One JSONL transcript record can be a long tool output; beyond this the
	// line is drained and counted instead of growing memory without bound.
	flushLineLimit = 16 << 20
)

// The name of a text block differs per provider; measured 2026-08-28: Claude
// writes `text`, Codex writes `input_text`/`output_text`. A reader that looks
// only for `text` extracted ZERO turns from a Codex transcript and silently
// wrote nothing.
var textBlockTypes = map[string]bool{"text": true, "input_text": true, "output_text": true}

type turn struct{ who, text string }

// turnCollector keeps the close path memory-bounded: the signature covers
// every turn, the digest keeps only the newest flushTurnCap, and the handoff
// card only needs the first and last real user prompt.
type turnCollector struct {
	h      hash.Hash
	total  int
	recent []turn
	first  string
	last   string
}

func newTurnCollector(tool, session string) *turnCollector {
	c := &turnCollector{h: sha256.New()}
	fmt.Fprintf(c.h, "%d:%s%d:%s", len(tool), tool, len(session), session)
	return c
}

func (c *turnCollector) add(t turn) {
	c.total++
	fmt.Fprintf(c.h, "%d:%s%d:%s", len(t.who), t.who, len(t.text), t.text)
	if len(c.recent) < flushTurnCap {
		c.recent = append(c.recent, t)
	} else {
		copy(c.recent, c.recent[1:])
		c.recent[len(c.recent)-1] = t
	}
	if t.who == whoLabel(true) && !syntheticPrompt(t.text) {
		if c.first == "" {
			c.first = t.text
		}
		c.last = t.text
	}
}

func (c *turnCollector) signature() string {
	return fmt.Sprintf("%x", c.h.Sum(nil))
}

func (c *turnCollector) prompts() (first, last string) {
	return oneLine(redactPrompt(c.first), 160), oneLine(redactPrompt(c.last), 160)
}

// collectText pulls only the PLAIN TEXT out of a message body. Tool calls, tool
// results and thinking blocks are skipped: they are the trace of execution, not
// the conversation, and they push the real exchange past the cap.
func collectText(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, raw := range v {
			switch p := raw.(type) {
			case string:
				if s := strings.TrimSpace(p); s != "" {
					parts = append(parts, s)
				}
			case map[string]any:
				kind, _ := p["type"].(string)
				if !textBlockTypes[kind] {
					continue
				}
				if s, _ := p["text"].(string); strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func claudeTurn(d map[string]any) (turn, bool) {
	kind, _ := d["type"].(string)
	if kind != "user" && kind != "assistant" {
		return turn{}, false
	}
	msg, ok := d["message"].(map[string]any)
	if !ok {
		return turn{}, false
	}
	text := collectText(msg["content"])
	if text == "" {
		return turn{}, false
	}
	return turn{whoLabel(kind == "user"), text}, true
}

func turnsClaude(records []map[string]any) []turn {
	var out []turn
	for _, d := range records {
		if t, ok := claudeTurn(d); ok {
			out = append(out, t)
		}
	}
	return out
}

// Hermes keeps sessions in SQLite and exports them with `hermes sessions
// export`; the exported shape is the same OpenAI message form Codex uses, so
// the Codex reader serves both. No SQLite parser is written.
func codexTurn(d map[string]any) (turn, bool) {
	if kind, _ := d["type"].(string); kind != "response_item" {
		return turn{}, false
	}
	payload, ok := d["payload"].(map[string]any)
	if !ok {
		return turn{}, false
	}
	if kind, _ := payload["type"].(string); kind != "message" {
		return turn{}, false
	}
	role, _ := payload["role"].(string)
	if role != "user" && role != "assistant" {
		return turn{}, false
	}
	text := collectText(payload["content"])
	if text == "" {
		return turn{}, false
	}
	return turn{whoLabel(role == "user"), text}, true
}

func turnsCodex(records []map[string]any) []turn {
	var out []turn
	for _, d := range records {
		if t, ok := codexTurn(d); ok {
			out = append(out, t)
		}
	}
	return out
}

func whoLabel(isUser bool) string {
	if isUser {
		return "Kullanici"
	}
	return "Ajan"
}

// readJSONL streams parsed records to fn instead of holding the whole
// transcript in memory. A line over flushLineLimit is drained (its remainder
// discarded up to '\n') and counted: it must not silence the lines that follow.
func readJSONL(path string, fn func(map[string]any)) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	skipped := 0
	for {
		var line []byte
		oversized, eof := false, false
		for {
			part, isPrefix, errLine := br.ReadLine()
			if errLine == io.EOF {
				eof = true
			} else if errLine != nil {
				return skipped
			}
			if !oversized {
				if len(line)+len(part) > flushLineLimit {
					oversized = true
					line = nil
					skipped++
				} else {
					line = append(line, part...)
				}
			}
			if !isPrefix {
				break
			}
		}
		if !oversized {
			if trimmed := strings.TrimSpace(string(line)); trimmed != "" {
				var rec map[string]any
				if json.Unmarshal([]byte(trimmed), &rec) == nil {
					fn(rec)
				}
			}
		}
		if eof {
			break
		}
	}
	return skipped
}

// digestBody joins the last turns under the cap, always cutting at a TURN
// BOUNDARY: slicing mid-character-count makes the conversation lie, because
// half a sentence says something else. clipped reports that not every provided
// turn is present verbatim (turn cap, char cap or a single clipped turn), which
// makes legacy dedupe unsafe.
func digestBody(turns []turn) (string, int, bool) {
	sel := turns
	clipped := false
	if len(sel) > flushTurnCap {
		sel = sel[len(sel)-flushTurnCap:]
		clipped = true
	}
	var blocks []string
	total := 0
	for i := len(sel) - 1; i >= 0; i-- {
		prefix := "**" + sel[i].who + ":** "
		block := prefix + sel[i].text
		blockLen := len([]rune(block))
		if len(blocks) > 0 {
			blockLen += 2 // blocks are joined with "\n\n"
		}
		if total+blockLen > flushCharCap {
			if len(blocks) > 0 {
				clipped = true
				break
			}
			// A single turn larger than the cap is clipped (rune-safe) and
			// marked, instead of letting the whole segment exceed the cap.
			room := flushCharCap - len([]rune(prefix)) - 1
			if room < 0 {
				room = 0
			}
			block = prefix + clip(sel[i].text, room) + "…"
			blockLen = len([]rune(block))
			clipped = true
		}
		blocks = append(blocks, block)
		total += blockLen
	}
	for i, j := 0, len(blocks)-1; i < j; i, j = i+1, j-1 {
		blocks[i], blocks[j] = blocks[j], blocks[i]
	}
	return strings.Join(blocks, "\n\n"), len(blocks), clipped
}

// FlushOptions carries what the close hook was told about the session.
type FlushOptions struct {
	Repo       string
	Transcript string
	Tool       string
	Reason     string
	Now        time.Time
}

// hermesExport writes a Hermes session out to a temporary JSONL and returns
// its path, or "" on failure. The caller owns the private parent directory.
func hermesExport(sessionID string) string {
	bin, err := exec.LookPath("hermes")
	if err != nil {
		return ""
	}
	dir, err := os.MkdirTemp("", "ctx-hermes-*")
	if err != nil {
		return ""
	}
	target := filepath.Join(dir, "session.jsonl")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "sessions", "export", "--format", "jsonl",
		"--session-id", sessionID, "--redact", "--yes", target)
	if cmd.Run() == nil {
		if st, err := os.Lstat(target); err == nil && st.Mode().IsRegular() {
			return target
		}
	}
	os.RemoveAll(dir)
	return ""
}

// HookFlush reports persistence errors on stderr without breaking the hook.
func HookFlush(env Env, opts FlushOptions) int {
	if os.Getenv(flushRecursionEnv) != "" {
		return 0
	}
	tool := opts.Tool
	if tool == "" {
		tool = "claude"
	}

	// Claude Code / Hermes hooks hand the session over as JSON on STDIN;
	// `--transcript` exists for manual calls and tests. Empty or malformed
	// stdin exits quietly — a hook NEVER breaks the session.
	path, temp := opts.Transcript, ""
	session, cwd := "", ""
	if path == "" {
		if raw, err := io.ReadAll(io.LimitReader(env.stdin(), flushStdinCap)); err == nil && len(raw) > 0 {
			var payload map[string]any
			if json.Unmarshal(raw, &payload) == nil {
				session, _ = payload["session_id"].(string)
				cwd, _ = payload["cwd"].(string)
				if s, _ := payload["transcript_path"].(string); s != "" {
					path = s
				} else if s, _ := payload["transcript"].(string); s != "" {
					path = s
				} else if s, _ := payload["session_id"].(string); s != "" && tool == "hermes" {
					// Hermes hands over a session_id, not a file: the session
					// lives in SQLite. Exporting through the tool's OWN
					// supported interface beats parsing its schema, which would
					// break silently the moment that schema changes.
					if exported := hermesExport(s); exported != "" {
						path, temp = exported, filepath.Dir(exported)
					}
				}
			}
		}
	}
	if path == "" {
		return 0
	}
	if temp != "" {
		defer os.RemoveAll(temp)
	} else if !filepath.IsAbs(path) && filepath.IsAbs(cwd) {
		path = filepath.Join(cwd, path)
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return 0
	}
	if session == "" {
		// Manual calls have no ID. Never put the full path in a card.
		absolute, err := filepath.Abs(path)
		if err != nil {
			if env.Err != nil {
				env.errorf("UYARI: Dökümün tam yolu belirlenemedi.\n")
			}
			return 0
		}
		if real, err := filepath.EvalSymlinks(absolute); err == nil {
			absolute = real
		}
		session = sessionKey(tool + "\x00" + absolute)
	}

	collector := newTurnCollector(tool, session)
	var skipped int
	switch tool {
	case "claude":
		skipped = readJSONL(path, func(d map[string]any) {
			if t, ok := claudeTurn(d); ok {
				collector.add(t)
			}
		})
	case "codex", "hermes":
		skipped = readJSONL(path, func(d map[string]any) {
			if t, ok := codexTurn(d); ok {
				collector.add(t)
			}
		})
	default:
		return 0
	}
	if skipped > 0 && env.Err != nil {
		env.errorf("UYARI: %s: %d satir %d MiB satir sinirini asti, atlanip devam edildi.\n",
			filepath.Base(path), skipped, flushLineLimit>>20)
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	reason := opts.Reason
	if reason == "" {
		reason = "sessionend"
	}
	if reason == "precompact" {
		// The context is about to be summarised: notes recall said were "still
		// in the context" will not be, and the continuity block may be needed
		// again. Per-session markers start over.
		resetSessionMarkers(session)
	}

	if collector.total < flushMinTurns {
		if reason == "sessionend" {
			requestSync(0)
		}
		return 0 // too short to be worth capturing — correct, not an error
	}
	if reason == "sessionend" {
		defer requestSync(0)
		first, last := collector.prompts()
		if err := recordHandoffPrompts(opts.Repo, session, cwd, first, last, now); err != nil && env.Err != nil {
			env.errorf("UYARI: Son-Oturum.md yazılamadı: %v\n", err)
		}
	}

	ctx, err := store.LoadContext(opts.Repo)
	if err != nil {
		return 0
	}
	if err := writePendingFrom(ctx.MemoryPath, tool, session, path, reason, collector, now); err != nil && env.Err != nil {
		env.errorf("UYARI: .pending yazılamadı: %v\n", err)
	}
	return 0
}

func writePending(memory, tool, session, path, reason string, turns []turn, now time.Time) error {
	collector := newTurnCollector(tool, session)
	for _, t := range turns {
		collector.add(t)
	}
	return writePendingFrom(memory, tool, session, path, reason, collector, now)
}

func writePendingFrom(memory, tool, session, path, reason string, collector *turnCollector, now time.Time) error {
	// Frame each field before clipping. Neither the timestamp nor hook reason identifies a retry.
	sig := collector.signature()
	stamp := now.Format("20060102-150405")
	digest, shown, clipped := digestBody(collector.recent)
	// Old Markdown lacks framing: a clipped tail or extra turn-like boundary is ambiguous.
	canVerify := !clipped && shown == collector.total && strings.Count(digest, "\n\n**") == shown-1
	count := strconv.Itoa(collector.total)
	legacy := filepath.Base(path) + "·" + count
	previous := sessionKey(tool + "\x00" + session + "\x00" + count)
	body := "<!-- ctx:flush imza=" + sig + " sebep=" + reason + " -->\n" +
		"# Kaydedilmemis oturum dokumu — " + stamp + "\n\n" +
		"Arac: `" + tool + "` · kaynak: `" + filepath.Base(path) + "` · " +
		count + " tur (son " + strconv.Itoa(shown) + " tanesi asagida).\n\n" +
		"Bu HAM dokumdur, not degildir. Kalici bulgu varsa uygun klasore yaz,\n" +
		"sonra `ctx close --note <yol>` calistir ve bu dosyayi SIL.\n\n---\n\n" +
		digest + "\n"
	dir := filepath.Join(memory, filepath.FromSlash(flushDir))
	keep := store.MemoryConfig(memory).Int("pending_keep_days", pendingKeepDays)
	err := withFlushLock(dir, func() error {
		prunePending(dir, keep, now)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		suffix := "-" + sig + ".md"
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, tool+"-") || !strings.HasSuffix(name, ".md") || !entry.Type().IsRegular() {
				continue
			}
			if strings.HasSuffix(name, suffix) {
				return nil
			}
			oldName := len(name) == len(tool+"-"+stamp+".md") || strings.HasSuffix(name, "-"+previous+".md")
			if canVerify && oldName && matchesLegacyDigest(filepath.Join(dir, name), legacy, previous, digest) {
				return nil
			}
		}
		return writeFlushFile(filepath.Join(dir, tool+"-"+stamp+suffix), body)
	})
	if errors.Is(err, errFlushLockTimeout) {
		// Kilit alinamadi (eszamanli kapanis): ayni imzali dosya varsa yazma;
		// yoksa zaman damgasi icermeyen sabit adla atomik yaz.
		return writePendingLockless(dir, tool, sig, body)
	}
	return err
}

func writePendingLockless(dir, tool, sig, body string) error {
	matches, err := filepath.Glob(filepath.Join(dir, "*-"+sig+".md"))
	if err != nil {
		return err
	}
	if len(matches) > 0 {
		return nil
	}
	return writeFlushFile(filepath.Join(dir, tool+"-"+sig+".md"), body)
}

func matchesLegacyDigest(path, legacy, previous, digest string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	first, rest, _ := strings.Cut(string(raw), "\n")
	sig, _, ok := strings.Cut(first, " sebep=")
	if !ok || (sig != "<!-- ctx:flush imza="+legacy && sig != "<!-- ctx:flush imza="+previous) {
		return false
	}
	_, body, found := strings.Cut(rest, "\n---\n\n")
	return found && body == digest+"\n"
}

// resetSessionMarkers removes a session's temp markers: the recall seen-files
// of the lead and every subagent, and the continuity-block marker.
func resetSessionMarkers(session string) {
	key := sessionKey(session)
	for _, pattern := range []string{"ctx-recall-" + key + "*.txt", "ctx-prompt-" + key + ".txt"} {
		if matches, err := filepath.Glob(filepath.Join(os.TempDir(), pattern)); err == nil {
			for _, m := range matches {
				os.Remove(m)
			}
		}
	}
}

// pendingDigests lists the raw digests waiting to be turned into notes, oldest
// first by modification time (name breaks ties). Name order alone would put a
// timestamp-free lockless recovery file (`tool-<sig>.md`) after every stamped
// digest regardless of when it was written.
func pendingDigests(memory string) []string {
	hits, err := filepath.Glob(filepath.Join(memory, filepath.FromSlash(flushDir), "*.md"))
	if err != nil {
		return nil
	}
	type digestFile struct {
		path string
		mod  time.Time
	}
	entries := make([]digestFile, 0, len(hits))
	for _, p := range hits {
		var mod time.Time
		if st, err := os.Stat(p); err == nil {
			mod = st.ModTime()
		}
		entries = append(entries, digestFile{p, mod})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].mod.Equal(entries[j].mod) {
			return entries[i].mod.Before(entries[j].mod)
		}
		return entries[i].path < entries[j].path
	})
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.path
	}
	return out
}

// pendingKeepDays bounds how long a raw digest waits. A digest is a safety net
// for a session that closed without a capture decision, but the hook writes one
// for EVERY session, decided or not: on yapit 94 piled up in a month (1.2 MB of
// transcripts that may carry PII), and the capture check only ever shows the
// last three. Older than this, the finding was either captured or is lost to
// memory anyway; the harness keeps its own transcript longer.
const pendingKeepDays = 7

// prunePending removes digests older than keepDays (0 or less: keep all).
func prunePending(dir string, keepDays int, now time.Time) {
	if keepDays <= 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	cutoff := now.AddDate(0, 0, -keepDays)
	old, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		return
	}
	for _, p := range old {
		if st, err := os.Stat(p); err == nil && st.ModTime().Before(cutoff) {
			os.Remove(p)
		}
	}
}

// pendingBacklog summarises the digests still waiting: how many, how old the
// oldest is, and in how many days the prune will delete it unread. Measured on
// yapit (2026-10-28): 35 digests sat for up to 7 days while the capture check
// showed only the last three; about half held findings recorded nowhere else,
// and the oldest were one flush away from being pruned unread.
func pendingBacklog(memory string, now time.Time) (count, oldestDays, pruneInDays int) {
	if now.IsZero() {
		now = time.Now()
	}
	var oldest time.Time
	for _, p := range pendingDigests(memory) {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		count++
		if oldest.IsZero() || st.ModTime().Before(oldest) {
			oldest = st.ModTime()
		}
	}
	if count == 0 {
		return 0, 0, -1
	}
	oldestDays = int(now.Sub(oldest).Hours() / 24)
	pruneInDays = -1
	if keep := store.MemoryConfig(memory).Int("pending_keep_days", pendingKeepDays); keep > 0 {
		if pruneInDays = keep - oldestDays; pruneInDays < 0 {
			pruneInDays = 0
		}
	}
	return count, oldestDays, pruneInDays
}

func pendingBacklogLine(memory string, now time.Time) string {
	count, oldest, prune := pendingBacklog(memory, now)
	if count == 0 {
		return ""
	}
	line := fmt.Sprintf("islenmemis ham dokum: %d (%s/, en eskisi %d gun)", count, flushDir, oldest)
	if prune >= 0 {
		line += fmt.Sprintf(" · en eskisi %d gun icinde OKUNMADAN budanir", prune)
	}
	return line
}
