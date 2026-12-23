package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// Handoff cards are written by the SessionEnd hook, not by the agent.
//
// "At session end, write your card" was a duty an agent cannot perform: it is
// never told when the session ends (the first card written by hand already
// missed its required time field). SPEC's own rule — mechanism, not discipline —
// applies: the flush hook has the transcript, so it writes a factual card:
// where, when, which project, the first and last thing the user asked, and the
// code HEAD. No model call, nothing inferred.

const handoffKeep = 5

// handoffCard renders one card. Prompts are clipped single lines.
func handoffCard(label, session, where, head string, first, last string, now time.Time) string {
	sid := session[:min(8, len(session))]
	if sid == "" {
		sid = "?"
	}
	lines := []string{"## " + now.Format("2006-01-02 15:04") + " · " + label + " · " + sid, ""}
	if where != "" {
		lines = append(lines, "- Yer: `"+where+"`"+headSuffix(head))
	}
	if first != "" {
		lines = append(lines, "- Ilk istek: "+first)
	}
	if last != "" && last != first {
		lines = append(lines, "- Son istek: "+last)
	}
	return strings.Join(lines, "\n")
}

func headSuffix(head string) string {
	if head == "" {
		return ""
	}
	return " · HEAD " + head
}

// oneLine squeezes a prompt into one clipped line.
func oneLine(s string, limit int) string {
	return clip(strings.Join(strings.Fields(s), " "), limit)
}

// userPrompts returns the user's real prompts (synthetic harness messages
// excluded), first and last.
func userPrompts(turns []turn) (first, last string) {
	for _, t := range turns {
		if t.who != whoLabel(true) || syntheticPrompt(t.text) {
			continue
		}
		if first == "" {
			first = t.text
		}
		last = t.text
	}
	return oneLine(first, 160), oneLine(last, 160)
}

// syntheticPrompt is a message the harness, not the user, put in the user
// slot: notifications, command echoes, caveats.
func syntheticPrompt(p string) bool {
	p = strings.TrimSpace(p)
	for _, prefix := range []string{"<task-notification>", "<system-reminder>", "<command-",
		"<local-command", "Caveat:", "<bash-", "<user-memory-input>"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// writeHandoffCard puts the card at the top of Son-Oturum.md, replacing an
// older card of the same session and keeping the newest handoffKeep.
func writeHandoffCard(memory, card, session string) error {
	path := filepath.Join(memory, profileDir, "Son-Oturum.md")
	return withFlushLock(filepath.Dir(path), func() error {
		return updateHandoff(path, card, session)
	})
}

func updateHandoff(path, card, session string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text := normalizeNewlines(string(raw))
	preamble := text
	if strings.HasPrefix(text, "## ") {
		preamble = ""
	} else if i := strings.Index(text, "\n## "); i >= 0 {
		preamble = text[:i]
	}
	// The visible prefix alone is not unique (e.g. date-based session IDs).
	marker := "<!-- ctx:session=" + sessionKey(session) + " -->"
	if session != "" {
		heading, body, _ := strings.Cut(card, "\n")
		card = heading + "\n" + marker + "\n" + body
	}
	cards := []string{card}
	for _, c := range splitCards(text) {
		_, body, _ := strings.Cut(c, "\n")
		line, _, _ := strings.Cut(body, "\n")
		if session != "" && line == marker {
			continue // this session's older card is replaced
		}
		cards = append(cards, c)
	}
	if len(cards) > handoffKeep {
		cards = cards[:handoffKeep]
	}
	preamble = strings.TrimRight(preamble, "\n")
	if preamble == "" {
		preamble = "# Son oturum"
	}
	out := preamble + "\n\n" + strings.Join(cards, "\n\n") + "\n"
	return writeFlushFile(path, out)
}

// recordHandoff is called by the SessionEnd flush.
func recordHandoff(repo, session, cwd string, turns []turn, now time.Time) error {
	g, ok := store.GlobalContext()
	if !ok {
		return nil
	}
	first, last := userPrompts(turns)
	if first == "" {
		return nil
	}
	start := repo
	if start == "" {
		start = cwd
	}
	label, head := "kisisel", ""
	if primary, err := store.LoadContext(start); err == nil && primary.Layer == store.LayerProject {
		label = primary.Data.Str("project")
		if top := git(start, "rev-parse", "--show-toplevel"); top != "" {
			head = git(top, "rev-parse", "--short", "HEAD")
		}
	}
	where := ""
	if cwd != "" {
		where = store.TildePath(cwd)
	}
	return writeHandoffCard(g.MemoryPath, handoffCard(label, session, where, head, first, last, now), session)
}

// sessionKey is the hash prefix used for per-session temp markers.
func sessionKey(session string) string {
	sum := sha256.Sum256([]byte(session))
	return hex.EncodeToString(sum[:8])
}

// RecapText answers a continuity question. Inside a project the PROJECT's own
// state leads (its CURRENT.md and open tasks) — "where were we" in yapit is
// about yapit — and the personal identity package follows.
func RecapText(repo, session string) string {
	layers := store.Layers(repo)
	if len(layers) == 0 {
		return ""
	}
	var parts []string
	for _, l := range layers {
		if l.Layer == store.LayerProject {
			if cur := projectState(l); cur != "" {
				parts = append(parts, cur)
			}
			continue
		}
		if block := ProfileBlock(l, session, profileBudget, true); block != "" {
			parts = append(parts, block)
		}
	}
	return strings.Join(parts, "\n\n---\n\n")
}

const projectStateBudget = 2500

func projectState(ctx store.Context) string {
	current := filepath.Join(ctx.MemoryPath, "sessions", "CURRENT.md")
	raw, err := os.ReadFile(current)
	if err != nil {
		return ""
	}
	shown := recallShownPath(ctx, "sessions/CURRENT.md")
	open := recallShownPath(ctx, "tasks/OPEN.md")
	return "PROJE DURUMU — " + ctx.Data.Str("project") + " (`" + shown + "`; acik isler `" + open + "`):\n\n" +
		clipText(strings.TrimSpace(normalizeNewlines(string(raw))), projectStateBudget, false, shown)
}

// RecapOptions configures `ctx recap`.
type RecapOptions struct {
	Repo string
}

// Recap prints the continuity answer: project state first, then identity.
func Recap(env Env, opts RecapOptions) int {
	text := RecapText(opts.Repo, "")
	if text == "" {
		env.printf("HATA: ne proje hafizasi ne genel katman bulundu.\n")
		return 2
	}
	env.printf("%s\n", text)
	return 0
}
