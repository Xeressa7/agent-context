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
	layers := store.Layers(repo)
	if len(layers) == 0 {
		return 0 // no memory in this project and no global layer: silence
	}
	var sections []string
	primary := layers[0]
	// Outside a project the user IS the subject: the identity package leads.
	if primary.Layer == store.LayerGlobal {
		if block := ProfileBlock(primary, "", payload.SessionID, profileBudget, true); block != "" {
			sections = append(sections, block)
		}
	}
	if autoIndexOn(primary.Data) {
		if body := layerMap(primary, indexBudgetFor(primary.Data)); body != "" {
			if primary.Personal {
				sections = append(sections, personalPrimaryText(primary, body))
			} else {
				sections = append(sections, projectMapText(body))
			}
		}
	}
	for _, g := range layers[1:] {
		// The user's rules hold in every session; the rest of the personal
		// layer is not paid for (owner's call, 2026-11-25).
		if rules := ProjectRulesBlock(g, primary.Data.Str("project")); rules != "" {
			sections = append(sections, rules)
		}
		if !autoIndexOn(g.Data) {
			continue
		}
		// In a project session the personal layer is a REFERENCE, not a map:
		// every project session would otherwise pay for notes about the user's
		// scanner and RDP setup (the owner's call, 2026-11-25: "bir referans
		// yetmez mi — maliyetsiz saglamamiz lazim"). `global_layer: full` opts
		// back into the map.
		if !strings.EqualFold(strings.TrimSpace(layers[0].Data.Str("global_layer")), "full") {
			sections = append(sections, globalReferenceText(g))
			continue
		}
		if g.Data.Str("index_style") == "" {
			g.Data = withField(g.Data, "index_style", "adlar")
		}
		if body := layerMap(g, g.Data.Int("index_budget", globalIndexBudget)); body != "" {
			sections = append(sections, globalSecondaryText(g, body))
		}
	}
	if len(sections) == 0 {
		return 0 // manuel profil: oturum haritasız açılır
	}
	out, err := hookOutput(strings.Join(sections, "\n\n---\n\n"))
	if err != nil {
		return 0
	}
	env.printf("%s\n", out)
	return 0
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
	return "KISISEL KATMAN `" + store.TildePath(ctx.MemoryPath) + "` (kullanici/makine bilgisi, kimlik `" +
		profileDir + "/`; bu oturuma yuklenmedi). Gerekirse `ctx search --layer genel \"<sorgu>\"`; " +
		"kisisel bulgu `ctx close --layer genel --note <yol>`."
}

// hookPayload is the part of the harness's stdin JSON the hooks use.
type hookPayload struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Prompt    string `json:"prompt"`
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
// except a continuity question ("nerede kalmistik", "beni hatirliyor musun"),
// which brings the identity package — anywhere, including project sessions,
// where it is otherwise never loaded. Cost is paid only when asked.
func HookPrompt(env Env, repo string) int {
	payload := readHookPayload(env)
	if !isContinuityQuestion(payload.Prompt) {
		return 0
	}
	if repo == "" {
		repo = payload.Cwd
	}
	layers := store.Layers(repo)
	if len(layers) == 0 {
		return 0
	}
	project := ""
	if layers[0].Layer == store.LayerProject {
		project = layers[0].Data.Str("project")
	}
	for _, g := range layers {
		if g.Layer != store.LayerGlobal {
			continue
		}
		block := ProfileBlock(g, project, payload.SessionID, profileBudget, true)
		if block == "" {
			return 0
		}
		out, err := hookOutputFor("UserPromptSubmit", "DEVAM SORUSU — kimlik paketi:\n\n"+block)
		if err != nil {
			return 0
		}
		env.printf("%s\n", out)
		return 0
	}
	return 0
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
