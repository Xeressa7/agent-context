package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/core"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// The identity package: four hand-edited files under <personal memory>/profil/
// that tell an agent who it is working with. They are not notes (not on the
// map, not searched as notes): they are injected, under a budget, where the
// user is the subject — sessions outside any project, and any session where
// the user asks a continuity question ("nerede kalmistik", "beni hatirliyor
// musun"). A project session pays for none of it: its personal layer is a
// one-line reference (see HookIndex).
//
// Concepts from avenoxai/avenoxbeyin's Companion (MIT): per-file minimum
// budget shares with redistribution, explicit clipping markers, the newest
// handoff card only, a brief view of open topics, `now=` so the agent never
// guesses the date. Code is not shared.

const profileDir = "profil"

// profileBudget is the identity block's ceiling when the personal layer is
// primary or a continuity question asked for it. Claude Code spills hook
// context over 10,000 characters into a file and shows the model a ~2,000
// character preview, so the whole envelope must stay well under that.
const profileBudget = 5000

type profilePart struct {
	file, title string
	floor       float64 // guaranteed share of the budget when everything does not fit
}

// Output order. Priority for leftover budget is the same order: who the user
// is, then their rules, then where the last session stopped, then open topics.
var profileParts = []profilePart{
	{"Kimlik.md", "Kimlik", 0.08},
	{"Kurallar.md", "Kurallar", 0.40},
	{"Son-Oturum.md", "Son oturum", 0.15},
	{"Konular.md", "Acik konular", 0.12},
}

// profileNow is the clock the block reports; tests pin it.
var profileNow = time.Now

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	scopeTag    = regexp.MustCompile(`(?i)\[(?:kapsam|scope)\s*:\s*([^\]]+)\]`)
)

// globalScopeWords mean "every project" in a scope tag.
var globalScopeWords = map[string]bool{"genel": true, "global": true, "all": true, "herkes": true, "hepsi": true}

// profileText reads one profile file without its frontmatter, HTML comments
// (the templates' instructions) and top-level title.
func profileText(memory, file string) string {
	raw, err := os.ReadFile(filepath.Join(memory, profileDir, file))
	if err != nil {
		return ""
	}
	body := core.SplitBody(normalizeNewlines(string(raw)))
	body = htmlComment.ReplaceAllString(body, "")
	var keep []string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "# ") {
			continue
		}
		keep = append(keep, line)
	}
	return strings.TrimSpace(collapseBlankLines(strings.Join(keep, "\n")))
}

func collapseBlankLines(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

// scopedRules drops rules tagged for OTHER projects. A rule tagged
// `[kapsam: yapit]` is shown only when the active project is yapit; untagged
// and `[kapsam: genel]` rules are shown everywhere. Outside any project
// (project == "") only untagged/global rules remain.
func scopedRules(text, project string) string {
	project = core.Fold(strings.TrimSpace(project))
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		m := scopeTag.FindStringSubmatch(line)
		if m == nil {
			keep = append(keep, line)
			continue
		}
		for _, v := range strings.Split(m[1], ",") {
			v = core.Fold(strings.TrimSpace(v))
			if globalScopeWords[v] || (project != "" && v == project) {
				keep = append(keep, line)
				break
			}
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// newestCard is the first `## ` section: cards are written newest on top.
func newestCard(text string) string {
	start := strings.Index(text, "## ")
	if start < 0 {
		return text
	}
	if start > 0 && text[start-1] != '\n' {
		return text
	}
	rest := text[start+3:]
	if end := strings.Index(rest, "\n## "); end >= 0 {
		return strings.TrimSpace(text[start : start+3+end])
	}
	return strings.TrimSpace(text[start:])
}

// topicsBrief keeps each topic's heading, status and next step.
func topicsBrief(text string) string {
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		folded := core.Fold(line)
		if strings.HasPrefix(line, "### ") ||
			strings.Contains(folded, "**durum:**") || strings.Contains(folded, "**sonraki adim:**") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

// allocate shares the budget: everything when it fits; otherwise each part
// gets up to its floor, and what is left goes to unmet needs in priority order.
func allocate(needs []int, budget int) []int {
	total := 0
	for _, n := range needs {
		total += n
	}
	alloc := make([]int, len(needs))
	if total <= budget {
		copy(alloc, needs)
		return alloc
	}
	left := budget
	for i, n := range needs {
		a := min(n, int(profileParts[i].floor*float64(budget)))
		alloc[i] = a
		left -= a
	}
	for i, n := range needs {
		if left <= 0 {
			break
		}
		extra := min(n-alloc[i], left)
		alloc[i] += extra
		left -= extra
	}
	return alloc
}

// clipText fits text into limit runes with an explicit marker. Rules keep
// head AND tail: the newest rules are appended at the bottom.
func clipText(text string, limit int, headTail bool, source string) string {
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	marker := "\n[... kirpildi (" + itoa(limit) + "/" + itoa(len(r)) + " karakter) — tam metin: " + source + "]"
	room := limit - len([]rune(marker))
	if room < 40 {
		return strings.TrimSpace(marker)
	}
	if headTail {
		head := room / 2
		return string(r[:head]) + marker + "\n" + string(r[len(r)-(room-head):])
	}
	return string(r[:room]) + marker
}

// ProfileBlock renders the identity package for the global layer. It returns
// "" when the package is empty and onboard is false; with onboard it asks the
// agent to get to know the user instead.
func ProfileBlock(g store.Context, project, session string, budget int, onboard bool) string {
	mem := store.TildePath(g.MemoryPath)
	texts := make([]string, len(profileParts))
	needs := make([]int, len(profileParts))
	empty := true
	for i, p := range profileParts {
		t := profileText(g.MemoryPath, p.file)
		switch p.file {
		case "Kurallar.md":
			t = scopedRules(t, project)
		case "Son-Oturum.md":
			t = newestCard(t)
		case "Konular.md":
			t = topicsBrief(t)
		}
		texts[i] = t
		needs[i] = len([]rune(t))
		if t != "" {
			empty = false
		}
	}

	sid := session
	if len(sid) > 8 {
		sid = sid[:8]
	}
	if sid == "" {
		sid = "?"
	}
	header := "KIMLIK PAKETI (`" + mem + "/" + profileDir + "/`) — oturum=" + sid +
		"; simdi=" + profileNow().Format("2006-01-02 15:04 -07:00") + " (tarihi buradan al, tahmin etme)"

	if empty {
		if !onboard {
			return ""
		}
		return header + "\n\nKimlik paketi BOS: kullaniciyi tanimiyorsun. Isi bolmeden uygun bir anda en cok " +
			"3 kisa soru sor (nasil hitap edilsin, ne is yapiyor, nasil bir yardimci istiyor) ve " +
			"cevaplari `" + mem + "/" + profileDir + "/Kimlik.md`'ye yaz. Uydurma bilgi yazma."
	}

	alloc := allocate(needs, budget)
	sections := []string{header}
	for i, p := range profileParts {
		if texts[i] == "" {
			continue
		}
		source := mem + "/" + profileDir + "/" + p.file
		sections = append(sections, "### "+p.title+"\n"+
			clipText(texts[i], alloc[i], p.file == "Kurallar.md", source))
	}
	sections = append(sections, "Bakim: kullanici bir seyi duzeltirse HEMEN `Kurallar.md`'ye tek satir kural + "+
		"tek cumle gerekce (projeye ozelse satir basina `[kapsam: <proje>]`). Oturum sonunda "+
		"`Son-Oturum.md`'nin EN USTUNE kendi kartini yaz: `## TARIH SAAT · etiket · "+sid+"` (yalniz kendi "+
		"kartin; en cok 5 kart). `Konular.md` yerinde guncellenir. Dosyalar: `"+mem+"/"+profileDir+"/`.")
	return strings.Join(sections, "\n\n")
}

// projectRulesBudget caps the rules a project session loads from the
// personal layer: rules are the one part of the identity package that must be
// in force everywhere — a rule the agent never read is a rule it cannot keep.
const projectRulesBudget = 1500

// ProjectRulesBlock is the personal layer's rules for a project session:
// untagged and `[kapsam: genel]` rules plus those tagged for this project.
// Identity, handoff cards and topics stay out (they cost every session and are
// one continuity question away).
func ProjectRulesBlock(g store.Context, project string) string {
	rules := scopedRules(profileText(g.MemoryPath, "Kurallar.md"), project)
	if rules == "" {
		return ""
	}
	source := store.TildePath(g.MemoryPath) + "/" + profileDir + "/Kurallar.md"
	return "KISISEL KURALLAR (her oturumda gecerli; kaynak `" + source + "`):\n" +
		clipText(rules, projectRulesBudget, true, source)
}

// continuityPatterns are folded substrings of questions about continuity or
// about the user themselves. Matching is on core.Fold text, so diacritics and
// case do not matter ("Nerede kalmıştık?" → "nerede kalmistik").
var continuityPatterns = []string{
	"nerede kal", "nerde kal", "nereden devam", "nerden devam", "kaldigimiz yer", "kaldigin yer",
	"beni hatirl", "beni taniyor", "beni tanir mi", "hatirliyor musun", "hatirladin mi",
	"en son ne yap", "son oturumda", "gecen sefer", "where were we", "remember me",
	"catch me up", "pick up where", "where did we leave",
}

// isContinuityQuestion reports a user prompt asking where things stand or
// whether the agent knows them. Synthetic prompts (harness notifications)
// never count.
func isContinuityQuestion(prompt string) bool {
	p := strings.TrimSpace(prompt)
	if strings.HasPrefix(p, "<task-notification>") || strings.HasPrefix(p, "<system-reminder>") {
		return false
	}
	folded := core.Fold(p)
	for _, pat := range continuityPatterns {
		if strings.Contains(folded, pat) {
			return true
		}
	}
	return false
}
