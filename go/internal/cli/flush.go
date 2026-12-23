package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
)

// The name of a text block differs per provider; measured 2026-08-28: Claude
// writes `text`, Codex writes `input_text`/`output_text`. A reader that looks
// only for `text` extracted ZERO turns from a Codex transcript and silently
// wrote nothing.
var textBlockTypes = map[string]bool{"text": true, "input_text": true, "output_text": true}

type turn struct{ who, text string }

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

func turnsClaude(records []map[string]any) []turn {
	var out []turn
	for _, d := range records {
		kind, _ := d["type"].(string)
		if kind != "user" && kind != "assistant" {
			continue
		}
		msg, ok := d["message"].(map[string]any)
		if !ok {
			continue
		}
		if text := collectText(msg["content"]); text != "" {
			out = append(out, turn{whoLabel(kind == "user"), text})
		}
	}
	return out
}

// Hermes keeps sessions in SQLite and exports them with `hermes sessions
// export`; the exported shape is the same OpenAI message form Codex uses, so
// the Codex reader serves both. No SQLite parser is written.
func turnsCodex(records []map[string]any) []turn {
	var out []turn
	for _, d := range records {
		if kind, _ := d["type"].(string); kind != "response_item" {
			continue
		}
		payload, ok := d["payload"].(map[string]any)
		if !ok {
			continue
		}
		if kind, _ := payload["type"].(string); kind != "message" {
			continue
		}
		role, _ := payload["role"].(string)
		if role != "user" && role != "assistant" {
			continue
		}
		if text := collectText(payload["content"]); text != "" {
			out = append(out, turn{whoLabel(role == "user"), text})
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

func readJSONL(path string) []map[string]any {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out
}

// digestBody joins the last turns under the cap, always cutting at a TURN
// BOUNDARY: slicing mid-character-count makes the conversation lie, because
// half a sentence says something else.
func digestBody(turns []turn) (string, int) {
	sel := turns
	if len(sel) > flushTurnCap {
		sel = sel[len(sel)-flushTurnCap:]
	}
	var blocks []string
	total := 0
	for i := len(sel) - 1; i >= 0; i-- {
		block := "**" + sel[i].who + ":** " + sel[i].text
		if total+len([]rune(block)) > flushCharCap && len(blocks) > 0 {
			break
		}
		blocks = append(blocks, block)
		total += len([]rune(block))
	}
	for i, j := 0, len(blocks)-1; i < j; i, j = i+1, j-1 {
		blocks[i], blocks[j] = blocks[j], blocks[i]
	}
	return strings.Join(blocks, "\n\n"), len(blocks)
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
		if raw, err := io.ReadAll(env.stdin()); err == nil && len(raw) > 0 {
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
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		return 0
	}

	var turns []turn
	records := readJSONL(path)
	switch tool {
	case "claude":
		turns = turnsClaude(records)
	case "codex", "hermes":
		turns = turnsCodex(records)
	default:
		return 0
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	reason := opts.Reason
	if reason == "" {
		reason = "sessionend"
	}
	if reason == "precompact" && session != "" {
		// The context is about to be summarised: notes recall said were "still
		// in the context" will not be, and the continuity block may be needed
		// again. Per-session markers start over.
		resetSessionMarkers(session)
	}

	if len(turns) < flushMinTurns {
		return 0 // too short to be worth capturing — correct, not an error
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
	if reason == "sessionend" {
		if err := recordHandoff(opts.Repo, session, cwd, turns, now); err != nil && env.Err != nil {
			env.errorf("UYARI: Son-Oturum.md yazılamadı: %v\n", err)
		}
	}

	ctx, err := store.LoadContext(opts.Repo)
	if err != nil {
		return 0
	}
	if err := writePending(ctx.MemoryPath, tool, session, path, reason, turns, now); err != nil && env.Err != nil {
		env.errorf("UYARI: .pending yazılamadı: %v\n", err)
	}
	return 0
}

func writePending(memory, tool, session, path, reason string, turns []turn, now time.Time) error {
	// Frame each field before clipping. Neither the timestamp nor hook reason identifies a retry.
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%d:%s", len(tool), tool, len(session), session)
	for _, t := range turns {
		fmt.Fprintf(h, "%d:%s%d:%s", len(t.who), t.who, len(t.text), t.text)
	}
	sig := fmt.Sprintf("%x", h.Sum(nil))
	stamp := now.Format("20060102-150405")
	digest, shown := digestBody(turns)
	// Old Markdown lacks framing: a clipped tail or extra turn-like boundary is ambiguous.
	canVerify := shown == len(turns) && strings.Count(digest, "\n\n**") == shown-1
	count := strconv.Itoa(len(turns))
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
	return withFlushLock(dir, func() error {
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

// pendingDigests lists the raw digests waiting to be turned into notes.
func pendingDigests(memory string) []string {
	hits, err := filepath.Glob(filepath.Join(memory, filepath.FromSlash(flushDir), "*.md"))
	if err != nil {
		return nil
	}
	sort.Strings(hits)
	return hits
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
