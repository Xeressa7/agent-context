package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/core"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// RECALL BY FILE: when the agent touches a file, the notes that name that file
// are put in front of it.
//
// Why a file and not the user's message: both were measured on yapit
// (2026-10-13, 204 notes, 268 real messages). Word matching on the message
// injected notes into 76 messages and most were unrelated — the messages are
// conversational ("bunu da commitle", "o işi bi incele") and name their topic
// rarely. A file path is not fuzzy: 174 of the 204 notes name at least one code
// file, and 416 of the 593 named files appear in exactly ONE note. Touching
// `seviye_talebi_service.py` finds `hakedis.md` and nothing else.
//
// This is also the cheapest answer to stale memory: the note describing a file
// surfaces exactly when that file is being read or changed — the moment a stale
// claim can do damage, and the moment it can be corrected.
//
// Like every hook: silent on any failure, exit 0.

const (
	recallEvent = "PostToolUse"
	recallTop   = 2
	// recallMaxNotes: a bare file name named by more notes than this is too
	// generic to point anywhere (yapit: `main.ts` 20 notes, `common.py` 14).
	// A note naming the file by a PATH (`app/api/x.py`) still counts.
	recallMaxNotes = 3
	// recallCatalog: a note naming more distinct files than this is a catalog
	// (yapit: the idea pool names 62; the median note names 4). It is found by
	// path, never by a bare name — otherwise it surfaces for half the code.
	recallCatalog = 50
)

// genericNames are file names that say nothing about WHICH file: matched only
// by path.
var genericNames = map[string]bool{
	"__init__.py": true, "conftest.py": true, "settings.py": true, "config.py": true,
	"utils.py": true, "utils.js": true, "common.py": true, "models.py": true, "schemas.py": true,
	"db.py": true, "api.js": true, "api.py": true, "main.py": true, "main.ts": true, "main.js": true,
	"index.js": true, "index.ts": true, "index.tsx": true, "app.py": true, "app.js": true,
	"package.json": true, "readme.md": true, "agents.md": true, "types.ts": true, "constants.js": true,
}

// fileRefPattern finds backticked spans that name a file with an extension,
// optionally followed by `:line` or a symbol.
var fileRefPattern = regexp.MustCompile("`([^`\\s:]*[A-Za-z0-9_\\-]\\.[A-Za-z0-9]{1,5})(?:[:\\s][^`]*)?`")

// fileRefs returns the file references in a note body, lower-cased and
// slash-normalized.
func fileRefs(body string) []string {
	var out []string
	for _, m := range fileRefPattern.FindAllStringSubmatch(body, -1) {
		ref := strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(m[1], `\`, "/")), "./")
		if strings.Contains(ref, "://") {
			continue
		}
		out = append(out, ref)
	}
	return out
}

type recallHit struct {
	rel, description string
	byPath           bool // matched a path, not just a bare name
	refs             int  // distinct files the note names: fewer = more specific
}

// RecallForFile lists the notes that name a file, path matches first. Exported
// for adapters (a Python harness, an MCP server) that want the hook's answer.
func RecallForFile(ctx store.Context, file string) ([]recallHit, error) {
	if ctx.Personal {
		return recallPersonal(ctx, file)
	}
	target := strings.ToLower(strings.ReplaceAll(file, `\`, "/"))
	base := target[strings.LastIndex(target, "/")+1:]
	if !strings.Contains(base, ".") {
		return nil, nil
	}
	// A note is never recalled for itself: editing memory is not code work.
	if mem, err := filepath.Abs(ctx.MemoryPath); err == nil {
		if abs, err := filepath.Abs(file); err == nil &&
			strings.HasPrefix(strings.ToLower(abs), strings.ToLower(mem)+string(filepath.Separator)) {
			return nil, nil
		}
	}

	notes, err := store.LoadNotes(ctx.MemoryPath)
	if err != nil {
		return nil, err
	}
	scope := store.RepoScope(ctx.Data)
	var byPath, byName []recallHit
	for _, n := range notes {
		if !core.Visible(n.FrontMatter, scope, false) || core.Private(n.FrontMatter) {
			continue
		}
		pathHit, nameHit := false, false
		// A file named only in the history is not what the note is about today.
		refs := fileRefs(core.CurrentBody(n.Body))
		distinct := map[string]bool{}
		for _, ref := range refs {
			distinct[ref[strings.LastIndex(ref, "/")+1:]] = true
		}
		for _, ref := range refs {
			refBase := ref[strings.LastIndex(ref, "/")+1:]
			switch {
			case strings.Contains(ref, "/") && (target == ref || strings.HasSuffix(target, "/"+ref)):
				pathHit = true
			case refBase == base && !genericNames[base] && len(distinct) <= recallCatalog:
				nameHit = true
			}
		}
		hit := recallHit{rel: n.Rel, description: n.FrontMatter["description"],
			byPath: pathHit, refs: len(distinct)}
		switch {
		case pathHit:
			byPath = append(byPath, hit)
		case nameHit:
			byName = append(byName, hit)
		}
	}
	if len(byName)+len(byPath) > recallMaxNotes {
		byName = nil // generic name: only path matches are trusted
	}
	// A path is precise even when several notes name it (yapit: four notes name
	// `backend/app/repositories/beton.py`); the most specific ones lead below.
	hits := append(byPath, byName...)
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].byPath != hits[j].byPath {
			return hits[i].byPath
		}
		if hits[i].refs != hits[j].refs {
			return hits[i].refs < hits[j].refs
		}
		return hits[i].rel < hits[j].rel
	})
	return hits, nil
}

// personalRefPattern is a backticked ABSOLUTE or home-relative path:
// `~/.zshrc`, `/etc/sudoers.d/10-x`, `~/bin/rdp-start`. A personal memory is
// about machine files, which are often dotfiles or have no extension at all —
// fileRefPattern needs a name-dot-extension and missed every one of them
// (measured 2026-11-25: ~/.zshrc and ~/bin/rdp-start recalled nothing).
var personalRefPattern = regexp.MustCompile("`((?:~|/)[^`\\s]+)`")

// recallPersonal matches EXACT paths only (after ~ expansion). No bare-name
// matching: a personal note naming `config.yaml` must not fire on every
// project's config.yaml.
func recallPersonal(ctx store.Context, file string) ([]recallHit, error) {
	abs, err := filepath.Abs(store.ExpandHome(file))
	if err != nil {
		return nil, nil
	}
	if mem, err := filepath.Abs(ctx.MemoryPath); err == nil &&
		strings.HasPrefix(strings.ToLower(abs), strings.ToLower(mem)+string(filepath.Separator)) {
		return nil, nil // editing memory is not machine work
	}
	target := strings.ToLower(filepath.ToSlash(abs))
	notes, err := store.LoadNotes(ctx.MemoryPath)
	if err != nil {
		return nil, err
	}
	var hits []recallHit
	for _, n := range notes {
		if !core.Visible(n.FrontMatter, nil, false) || core.Private(n.FrontMatter) {
			continue
		}
		distinct := map[string]bool{}
		hit := false
		for _, m := range personalRefPattern.FindAllStringSubmatch(core.CurrentBody(n.Body), -1) {
			ref := strings.ToLower(filepath.ToSlash(store.ExpandHome(m[1])))
			distinct[ref] = true
			if ref == target {
				hit = true
			}
		}
		if hit {
			hits = append(hits, recallHit{rel: n.Rel, description: n.FrontMatter["description"],
				byPath: true, refs: len(distinct)})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].refs != hits[j].refs {
			return hits[i].refs < hits[j].refs
		}
		return hits[i].rel < hits[j].rel
	})
	return hits, nil
}

// HookRecall is the PostToolUse hook for the file tools (Read/Edit/Write).
func HookRecall(env Env, repo string) int {
	raw, err := io.ReadAll(env.stdin())
	if err != nil || len(raw) == 0 {
		return 0
	}
	var payload struct {
		SessionID string         `json:"session_id"`
		AgentID   string         `json:"agent_id"`
		Cwd       string         `json:"cwd"`
		ToolInput map[string]any `json:"tool_input"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return 0
	}
	file := ""
	for _, key := range []string{"file_path", "notebook_path"} {
		if s, _ := payload.ToolInput[key].(string); s != "" {
			file = s
			break
		}
	}
	if file == "" {
		return 0
	}
	if repo == "" {
		repo = payload.Cwd
	}
	layers := store.Layers(repo)
	if len(layers) == 0 {
		return 0
	}

	// A note already shown in this session is not shown again: it is still in
	// the context, and repeating it is pure cost.
	seenPath := recallSeenPath(payload.SessionID, payload.AgentID)
	seen := map[string]bool{}
	if seenPath != "" {
		if b, err := os.ReadFile(seenPath); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				seen[l] = true
			}
		}
	}
	var lines, added []string
	for i, ctx := range layers {
		if !autoRecallOn(ctx.Data) {
			continue
		}
		hits, err := RecallForFile(ctx, file)
		if err != nil {
			continue
		}
		// The global layer is a guest in a project session: one note at most.
		limit := recallTop
		if i > 0 {
			limit = len(lines) + 1
		}
		for _, h := range hits {
			if len(lines) >= limit {
				break
			}
			// The seen key carries the layer for the global memory only, so a
			// project's existing seen-files keep matching unchanged.
			key := h.rel
			if ctx.Layer == store.LayerGlobal {
				key = store.LayerGlobal + ":" + h.rel
			}
			if seen[key] {
				continue
			}
			lines = append(lines, "- `"+recallShownPath(ctx, h.rel)+"` — "+shorten(h.description, 110))
			added = append(added, key)
		}
	}
	if len(lines) == 0 {
		return 0
	}

	out, err := hookEnvelope(recallEvent,
		"HAFIZA — `"+filepath.Base(file)+"` dosyasini anan not(lar):\n"+
			strings.Join(lines, "\n")+"\n"+
			"Bu dosyada is yapiyorsan notu AC. Not kodla celisiyorsa kod otoriterdir: "+
			"notu duzelt ya da kullaniciya bildir.")
	if err != nil {
		return 0
	}
	if _, err := fmt.Fprintf(env.Out, "%s\n", out); err != nil {
		return 0
	}
	// Seen is recorded only AFTER the output exists and was written: marking a
	// note seen when the write failed would hide it from the session for good.
	if seenPath != "" {
		if f, err := os.OpenFile(seenPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.WriteString(strings.Join(added, "\n") + "\n")
			f.Close()
		}
	}
	return 0
}

// hookEnvelope is hookOutputFor behind a variable so tests can force a failure;
// production code never replaces it.
var hookEnvelope = hookOutputFor

// recallShownPath spells a hit so the agent can open it from its working
// directory: relative to the manifest for a project, from $HOME for the global
// layer.
func recallShownPath(ctx store.Context, rel string) string {
	shown := filepath.Join(ctx.MemoryPath, filepath.FromSlash(rel))
	if ctx.Layer == store.LayerGlobal {
		return store.TildePath(shown)
	}
	if r, err := filepath.Rel(filepath.Dir(ctx.ManifestPath), shown); err == nil {
		shown = r
	}
	return filepath.ToSlash(shown)
}

// recallSeenPath is the per-session record of shown notes. It lives in the OS
// temp dir: it is session state, not memory, and must never be committed.
//
// Keyed by session AND agent: subagents fire PostToolUse with the lead's
// session_id, so a note "shown" to a subagent was marked seen and never reached
// the lead. The PreCompact flush clears these files (resetSessionMarkers).
func recallSeenPath(session, agent string) string {
	if session == "" {
		return ""
	}
	name := "ctx-recall-" + sessionKey(session)
	if agent != "" {
		sum := sha256.Sum256([]byte(agent))
		name += "-" + hex.EncodeToString(sum[:4])
	}
	return filepath.Join(os.TempDir(), name+".txt")
}

// autoRecallOn reports whether recall runs (`auto_recall`, default on).
func autoRecallOn(m store.Manifest) bool {
	return !autoOffValues[strings.ToLower(strings.TrimSpace(m.Str("auto_recall")))]
}
