package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/jsonx"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// SessionStart hooks, natively.
//
// These replace templates/hooks/*.py, which were thin wrappers: run a ctx
// command, wrap its stdout in the harness's JSON envelope, stay silent on any
// failure. Doing it in the binary removes the last reason the tool needed a
// Python interpreter installed.
//
// THE FIRST RULE IS SILENCE. A hook runs on every single session start; if it
// ever prints garbage, errors, or a traceback, it damages every session until
// somebody notices. So every failure path here returns quietly with exit 0:
// no memory configured, no manifest, unreadable corpus — all silent.

const hookEventName = "SessionStart"

// hookOutput builds the harness envelope. Key order is fixed and the encoding
// follows Python's json.dumps defaults, because this output replaces a Python
// hook's byte for byte.
func hookOutput(context string) (string, error) {
	return hookOutputFor(hookEventName, context)
}

// hookOutputFor is the same envelope for another hook event.
func hookOutputFor(event, context string) (string, error) {
	inner := jsonx.NewObject()
	inner.Set("hookEventName", event)
	inner.Set("additionalContext", context)
	outer := jsonx.NewObject()
	outer.Set("hookSpecificOutput", inner)
	return jsonx.MarshalCompact(outer)
}

// HookIndex prints the memory map into the session's context.
//
// Measured on 2026-08-12: a 21-note corpus went a whole session unopened,
// because nothing ever triggers a search. The old harness-native memory's one
// real advantage was that its index loaded for free every session. This puts it
// back — from `ctx index`, the SAME producer that fills the AGENTS.md block, so
// the harness-less tools and this one never disagree.
func HookIndex(env Env, repo string) int {
	payload := readHookPayload(env)
	// On resume the transcript already holds the first injection; a second
	// ~9K copy is pure cost. (startup, clear and compact do need it: after a
	// compaction earlier hook output survives only as a summary.)
	if payload.Source == "resume" {
		requestSync(0)
		return 0
	}
	// Notes written on another computer must be on the map below.
	if payload.Source == "compact" {
		requestSync(0)
	} else {
		syncNow(sessionStartWait)
	}
	markArrivalsSeen(payload.SessionID, payload.Source == "compact")
	layers := store.Layers(repo)
	if len(layers) == 0 {
		return 0 // no memory in this project and no global layer: silence
	}
	primary := layers[0]

	// Everything that is not the primary map is rendered first, so the map —
	// the only part that can shrink — gets what is left of the envelope.
	var lead, tail []string
	if primary.Layer == store.LayerGlobal {
		// Outside a project the user IS the subject: the identity package leads.
		if block := ProfileBlock(primary, payload.SessionID, profileBudget, true); block != "" {
			lead = append(lead, block)
		}
	}
	for _, g := range layers[1:] {
		if !autoIndexOn(g.Data) {
			continue
		}
		// In a project session the personal layer is a REFERENCE, not content
		// (owner's call 2026-11-25: "maliyetsiz saglamamiz lazim"); the user's
		// rules come through ~/.claude/CLAUDE.md, not through here.
		if !strings.EqualFold(strings.TrimSpace(primary.Data.Str("global_layer")), "full") {
			tail = append(tail, globalReferenceText(g))
			continue
		}
		if g.Data.Str("index_style") == "" {
			g.Data = withField(g.Data, "index_style", "adlar")
		}
		if body := layerMap(g, g.Data.Int("index_budget", globalIndexBudget)); body != "" {
			tail = append(tail, globalSecondaryText(g, body))
		}
	}

	if hint := firstNoteHint(repo, primary); hint != "" {
		tail = append(tail, hint)
	}
	if lines := memoryAttention(primary); lines != "" {
		tail = append(tail, lines)
	}

	var sections []string
	sections = append(sections, lead...)
	if autoIndexOn(primary.Data) {
		used := envelopeOverhead
		for _, t := range append(append([]string{}, lead...), tail...) {
			used += len([]rune(t)) + len(sectionSep)
		}
		budget := min(indexBudgetFor(primary.Data), envelopeBudget-used)
		if body := layerMap(primary, budget); body != "" {
			if primary.Personal {
				sections = append(sections, personalPrimaryText(primary, body))
			} else {
				sections = append(sections, projectMapText(body))
			}
		}
	}
	if len(sections) == 0 && len(tail) == 0 {
		return 0 // manuel profil: oturum haritasız açılır
	}
	suffix := strings.Join(tail, sectionSep)
	if len(sections) > 0 && suffix != "" {
		suffix = sectionSep + suffix
	}
	out, err := hookOutput(fitWithTail(strings.Join(sections, sectionSep), suffix))
	if err != nil {
		return 0
	}
	env.printf("%s\n", out)
	return 0
}

// envelopeBudget caps the WHOLE SessionStart injection. Claude Code saves an
// additionalContext over 10,000 characters to a file and shows the model a
// 2,000-character preview without asking it to read the file — the rest is
// silently gone. Measured 2026-11-25: yapit's session start was 9,725
// characters and growing ~2 notes a day, because the 16,000 map budget alone
// exceeded the cap and everything else was appended after it.
const envelopeBudget = 9000

// envelopeOverhead is what the map's own framing text adds around its body.
const envelopeOverhead = 600

const sectionSep = "\n\n---\n\n"

// fitEnvelope is the last guard: if the map could not shrink enough (names
// alone over budget), the text is cut at a line boundary with a marker
// rather than letting the harness truncate it silently.
func fitEnvelope(text string) string {
	return fitWithTail(text, "")
}

// Reserve the personal reference before trimming an oversized project map.
func fitWithTail(text, tail string) string {
	if len([]rune(tail)) > envelopeBudget/2 {
		text, tail = text+tail, ""
	}
	r := []rune(text)
	budget := envelopeBudget - len([]rune(tail))
	if len(r) <= budget {
		return text + tail
	}
	marker := "\n\n[... baglam tavani (" + itoa(envelopeBudget) + " karakter) asildi, kesildi — tam harita `ctx index`, arama `ctx search`]"
	cut := string(r[:budget-len([]rune(marker))])
	if i := strings.LastIndex(cut, "\n"); i > 0 {
		cut = cut[:i]
	}
	return cut + marker + tail
}

// globalIndexBudget caps the global layer's map INSIDE a project session. It is
// a guest there: the project map is the canonical one and already has the
// big budget (yapit's names-only map alone is ~10K characters).
const globalIndexBudget = 2000

func layerMap(ctx store.Context, budget int) string {
	body, err := IndexBodyBudgeted(ctx, budget)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(body)
}

// withField returns a copy of m with one scalar set; the layer's Data is shared
// with the caller and must not be mutated.
func withField(m store.Manifest, key, value string) store.Manifest {
	out := make(store.Manifest, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out[key] = store.Value{Text: value}
	return out
}

func projectMapText(body string) string {
	return "KANONIK HAFIZA HARITASI (her oturumda otomatik yuklenir — " +
		"harness auto-memory'si DEGIL, `context.yaml -> memory_path`):\n\n" +
		body +
		"\n\nKullanim: gorevin konusu yukaridaki bir satirla ortusuyorsa O NOTU AC " +
		"(tam metin orada; bu yalniz harita). Ortusme belirsizse " +
		"`ctx search \"<sorgu>\"`. Butun korpusu topluca yukleme. " +
		"Hafiza canli kodun yerine gecmez: `git log`/`git diff` otoriterdir."
}

// personalPrimaryText frames the global layer when it is the ONLY layer: a
// session outside any project. The code-project framing ("git log is
// authoritative") means nothing for a profile or a machine note.
func personalPrimaryText(ctx store.Context, body string) string {
	mem := store.TildePath(ctx.MemoryPath)
	return "KISISEL HAFIZA HARITASI (genel katman, `" + mem + "` — bu dizinin proje " +
		"hafizasi yok; kullanici, makine ve proje disi isler. Her oturumda otomatik yuklenir):\n\n" +
		body +
		"\n\nKullanim: not yolu `" + mem + "/<klasor>/<ad>.md`. Gorevin konusu bir satirla " +
		"ortusuyorsa O NOTU AC; belirsizse `ctx search \"<sorgu>\"`. Butun korpusu topluca " +
		"yukleme. Kalici kisisel/makine bulgusu buraya yazilir; oturum sonunda " +
		"`ctx close --note <yol>` ya da `ctx close --none \"<gerekce>\"`."
}

// globalReferenceText is the whole personal layer in a project session: one
// line saying it exists and how to reach it.
func globalReferenceText(ctx store.Context) string {
	mem := store.TildePath(ctx.MemoryPath)
	return "KISISEL KATMAN `" + mem + "` (kullanici/makine bilgisi; bu oturuma yuklenmedi). " +
		"Devam ya da kimlik sorusunda (\"nerede kalmistik\", \"beni taniyor musun\") `ctx recap`. " +
		"Kisisel arama `ctx search --layer genel \"<sorgu>\"`; kullanici kalici duzeltme yaparsa " +
		"`ctx rule \"kural — gerekce\"`; kisisel not kapanisi `ctx close --note " + mem + "/<yol>`."
}

// hookPayload is the part of the harness's stdin JSON the hooks use.
type hookPayload struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Prompt    string `json:"prompt"`
	Source    string `json:"source"` // SessionStart: startup | resume | clear | compact
}

// readHookPayload reads the hook's stdin JSON. A terminal is never read: a
// person running `ctx hook index` by hand would otherwise wait on stdin.
func readHookPayload(env Env) hookPayload {
	var p hookPayload
	if f, ok := env.In.(*os.File); ok {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return p
		}
	}
	raw, err := io.ReadAll(io.LimitReader(env.stdin(), 4<<20))
	if err != nil || len(raw) == 0 {
		return p
	}
	_ = json.Unmarshal(raw, &p)
	return p
}

// HookPrompt is the UserPromptSubmit hook. It is silent for every prompt
// except a continuity question, which brings `ctx recap`'s answer — inside a
// project, the project's own state first. Once per session (until the next
// compaction): the answer is then in the context. This is the fast path; the
// reference line tells the model to run `ctx recap` itself for the questions
// a pattern list cannot see.
func HookPrompt(env Env, repo string) int {
	payload := readHookPayload(env)
	if repo == "" {
		repo = payload.Cwd
	}
	news := arrivalLines(repo, payload.SessionID)
	recap := continuityText(repo, payload)
	if news == "" && recap == "" {
		return 0
	}
	if news != "" && recap != "" {
		news += sectionSep
	}
	out, err := hookOutputFor("UserPromptSubmit", news+recap)
	if err != nil {
		return 0
	}
	env.printf("%s\n", out)
	return 0
}

// continuityText answers a continuity question, once per session.
func continuityText(repo string, payload hookPayload) string {
	if !isContinuityQuestion(payload.Prompt) {
		return ""
	}
	marker := ""
	if payload.SessionID != "" {
		marker = filepath.Join(os.TempDir(), "ctx-prompt-"+sessionKey(payload.SessionID)+".txt")
		if _, err := os.Stat(marker); err == nil {
			return ""
		}
	}
	text := RecapText(repo, payload.SessionID)
	if text == "" {
		return ""
	}
	if marker != "" {
		os.WriteFile(marker, []byte("1\n"), 0o644)
	}
	return "DEVAM SORUSU — ctx recap:\n\n" + fitEnvelope(text)
}

// globalSecondaryText frames the global layer as a GUEST in a project session.
// Only the project map calls itself canonical; this block says what belongs
// where, because the failure it prevents is project facts leaking into the
// personal memory (and the reverse).
func globalSecondaryText(ctx store.Context, body string) string {
	mem := store.TildePath(ctx.MemoryPath)
	return "KISISEL KATMAN (genel hafiza `" + mem + "` — kullanici ve makine bilgisi; " +
		"proje bilgisi BURAYA YAZILMAZ, yukaridaki proje hafizasi kanoniktir):\n\n" +
		body +
		"\n\nNot yolu `" + mem + "/<klasor>/<ad>.md`. Arama: `ctx search --layer genel \"<sorgu>\"`. " +
		"Kisisel/makine bulgusu: nota yaz, sonra `ctx close --layer genel --note <yol>`."
}

// HookCaptureCheck warns when the PREVIOUS session closed without a capture
// decision.
//
// It never says "write this down" — that is judgement. It says the decision was
// never made, which is the one thing a tool can check. "No durable finding" is
// a valid decision; making none is not.
func HookCaptureCheck(env Env, repo string) int {
	// SessionStart also fires after a compaction and on resume — the SAME
	// session. "The previous session closed without a decision" would be false
	// there, and the digest it points at is this session's own PreCompact dump.
	switch readHookPayload(env).Source {
	case "compact", "resume":
		return 0
	}
	var buf bytes.Buffer
	// The check runs through the same Close code path the user would invoke,
	// so the hook can never drift from the command it is reporting on.
	code := Close(Env{Out: &buf, Err: &buf}, CloseOptions{Repo: repo, Check: true})
	if code != 1 {
		return 0 // 0 = decision current · 2 = no memory here — silent either way
	}
	warning := strings.TrimSpace(buf.String())
	if warning == "" {
		return 0
	}

	extra := ""
	if ctx, ctxErr := store.LoadContext(repo); ctxErr == nil {
		if pending := pendingDigests(ctx.MemoryPath); len(pending) > 0 {
			if len(pending) > 3 {
				pending = pending[len(pending)-3:]
			}
			var names []string
			for _, p := range pending {
				names = append(names, "  - "+flushDir+"/"+filepath.Base(p))
			}
			extra = "\n\nO oturumun HAM DOKUMU kancayla kaydedildi (okumak icin ac, " +
				"hepsini birden yukleme):\n" + strings.Join(names, "\n") + "\n" +
				"Bulguyu nota tasidiktan sonra dokum dosyasini SIL."
			if line := pendingBacklogLine(ctx.MemoryPath, time.Time{}); line != "" {
				extra += "\nToplam " + line + "."
			}
		}
	}

	out, err := hookOutput(
		"CAPTURE KARARI BEKLIYOR — onceki oturum kalici bulgu karari " +
			"verilmeden kapanmis:\n\n" + warning + extra + "\n\n" +
			"Bu oturumun SONUNDA karar ver: kalici bir bulgu varsa once " +
			"hafizaya yaz, sonra `ctx close --note <yol>`; " +
			"yoksa `ctx close --none \"gerekce\"`. Karar VERMEMEK gecersizdir. " +
			"Kullaniciyi simdi bununla mesgul etme — kapanista hallet.")
	if err != nil {
		return 0
	}
	env.printf("%s\n", out)
	return 0
}
