package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// The user's rules ride the NATIVE instruction channel, not a hook.
//
// A hook's additionalContext reaches the main session only: subagents load the
// CLAUDE.md hierarchy (including ~/.claude/CLAUDE.md) but are not documented to
// receive SessionStart output — an advisor subagent run on 2026-11-25 saw none
// of the rules the hook injected. ~/.claude/CLAUDE.md is user scope: every
// project, every subagent, re-read after /compact, and it costs the same bytes.
// So the file IMPORTS Kurallar.md instead of copying it: one source, edited in
// place. Codex reads ~/.codex/AGENTS.md and has no import, so it gets a
// generated copy between markers, refreshed by `ctx rule`.

const (
	rulesStart = "<!-- ctx:kurallar:basla -->"
	rulesEnd   = "<!-- ctx:kurallar:bitir -->"
)

// errRulesMarkup marks a corrupted marker layout (nested, duplicated or stray
// markers) that must never be edited automatically.
var errRulesMarkup = errors.New("kural isaretleri bozuk")

// claudeUserMemory is Claude Code's user-level instruction file.
func claudeUserMemory() string {
	return filepath.Join(claudeDir(), "CLAUDE.md")
}

func codexUserAgents() string {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return filepath.Join(dir, "AGENTS.md")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex", "AGENTS.md")
}

// rulesFile is the personal rules file of a global memory.
func rulesFile(memory string) string {
	return filepath.Join(memory, profileDir, "Kurallar.md")
}

// claudeRulesBlock is the marked block written into ~/.claude/CLAUDE.md.
func claudeRulesBlock(memory string) string {
	return rulesStart + "\n" +
		"<!-- agent-context genel katman: kullanicinin kurallari her oturumda ve alt ajanlarda gecerli. -->\n" +
		"@" + store.TildePath(rulesFile(memory)) + "\n" +
		rulesEnd
}

// codexRulesBlock is the generated copy for ~/.codex/AGENTS.md.
func codexRulesBlock(memory string) string {
	rules := profileText(memory, "Kurallar.md")
	return rulesStart + "\n" +
		"<!-- ctx rule / ctx bootstrap --global uretir; ELLE DUZENLEME — kaynak " +
		store.TildePath(rulesFile(memory)) + " -->\n" +
		"## Kullanicinin kurallari\n\n" + rules + "\n" +
		rulesEnd
}

// upsertBlock puts block into the file at path: replaces an existing marked
// block, or appends one. The rest of the file is never touched. It returns
// "+", "~" (replaced) or "=" (already current).
func upsertBlock(path, block string, write bool) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	text := string(raw)
	start := strings.Index(text, rulesStart)
	end := -1
	if start >= 0 {
		after := start + len(rulesStart)
		if rel := strings.Index(text[after:], rulesEnd); rel >= 0 {
			end = after + rel
			if strings.Contains(text[after:end], rulesStart) {
				return "", fmt.Errorf("%w: ic ice %s", errRulesMarkup, rulesStart)
			}
			suffix := text[end+len(rulesEnd):]
			if strings.Contains(suffix, rulesStart) || strings.Contains(suffix, rulesEnd) {
				return "", fmt.Errorf("%w: yinelenmis ya da artik isaret", errRulesMarkup)
			}
		}
	} else if strings.Contains(text, rulesEnd) {
		return "", fmt.Errorf("%w: %s icin acilis yok", errRulesMarkup, rulesEnd)
	}
	var updated, status string
	switch {
	case start >= 0 && end >= 0:
		updated = text[:start] + block + text[end+len(rulesEnd):]
		status = "~"
		if updated == text {
			return "=", nil
		}
	case start >= 0:
		// Açılış var, kapanış yok: yarım bloğu bozmamak için dosyaya dokunma.
		return "", fmt.Errorf("%w: kapanis isareti yok (%s); dosya elle duzeltilmeli", errRulesMarkup, rulesEnd)
	case text == "":
		updated, status = block+"\n", "+"
	default:
		sep := "\n"
		if !strings.HasSuffix(text, "\n") {
			sep = "\n\n"
		} else if !strings.HasSuffix(text, "\n\n") {
			sep = "\n"
		}
		updated, status = text+sep+block+"\n", "+"
	}
	if write {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
			return "", err
		}
	}
	return status, nil
}

// installRules wires the rules into the native instruction files and reports.
// Codex only when Codex is installed (its config dir exists).
func installRules(memory string, write bool) []string {
	var report []string
	path := claudeUserMemory()
	if status, err := upsertBlock(path, claudeRulesBlock(memory), write); err != nil {
		report = append(report, "! "+store.TildePath(path)+": "+err.Error())
	} else {
		report = append(report, status+" "+store.TildePath(path)+" · kurallar importu")
	}
	if codex := codexUserAgents(); codex != "" {
		if _, err := os.Stat(filepath.Dir(codex)); err == nil {
			if status, err := upsertBlock(codex, codexRulesBlock(memory), write); err != nil {
				report = append(report, "! "+store.TildePath(codex)+": "+err.Error())
			} else {
				report = append(report, status+" "+store.TildePath(codex)+" · kurallar kopyasi")
			}
		} else if !os.IsNotExist(err) {
			report = append(report, "! "+store.TildePath(codex)+": "+err.Error())
		}
	}
	return report
}

// RuleOptions configures `ctx rule`.
type RuleOptions struct {
	Text string
}

// syncRuleCopy refreshes the generated Codex copy after the source changed.
// A copy failure is a warning, not a failed rule: the source was written.
func syncRuleCopy(env Env, memory string) error {
	codex := codexUserAgents()
	if codex == "" {
		return nil
	}
	if _, err := os.Stat(codex); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		env.printf("! %s: %s\n", store.TildePath(codex), err)
		return err
	}
	if _, err := upsertBlock(codex, codexRulesBlock(memory), true); err != nil {
		env.printf("! codex kopyasi guncellenemedi (%s): %s\n", store.TildePath(codex), err)
		return err
	}
	return nil
}

// validateRuleCopy refuses a corrupted Codex marker layout BEFORE the source
// rule is written: failing on the copy after the append left a partial success
// (source changed, command exit 2). Missing or unreadable copies stay warnings.
func validateRuleCopy(env Env, memory string) error {
	codex := codexUserAgents()
	if codex == "" {
		return nil
	}
	if _, err := os.Stat(codex); err != nil {
		return nil
	}
	_, err := upsertBlock(codex, codexRulesBlock(memory), false)
	if errors.Is(err, errRulesMarkup) {
		env.printf("! codex kopyasi guncellenemedi (%s): %s\n", store.TildePath(codex), err)
		return err
	}
	return nil
}

// Rule appends one rule to the personal rules file. A correction becomes a
// rule in ONE call — the alternative ("edit Kurallar.md when corrected") was a
// duty written as an instruction, which agents do not reliably perform.
func Rule(env Env, opts RuleOptions) int {
	text := strings.Join(strings.Fields(opts.Text), " ")
	if text == "" {
		env.printf("HATA: kural metni bos. Ornek: ctx rule \"Talimatsiz commit yok — karar kullanicinin\"\n")
		return 2
	}
	if strings.Contains(text, rulesStart) || strings.Contains(text, rulesEnd) ||
		strings.Contains(text, "<!--") || strings.Contains(text, "-->") {
		env.printf("HATA: kural metni yonetim isareti iceremez\n")
		return 2
	}
	g, ok := store.GlobalContext()
	if !ok {
		env.printf("HATA: %s.\n", store.ErrNoGlobal)
		return 2
	}
	path := rulesFile(g.MemoryPath)
	line := "- " + strings.TrimPrefix(text, "- ")
	raw, _ := os.ReadFile(path)
	for _, existing := range strings.Split(string(raw), "\n") {
		if strings.EqualFold(strings.TrimSpace(existing), line) {
			env.printf("= kural zaten var: %s\n", line)
			if err := syncRuleCopy(env, g.MemoryPath); errors.Is(err, errRulesMarkup) {
				return 2
			}
			return 0
		}
	}
	if err := validateRuleCopy(env, g.MemoryPath); err != nil {
		return 2
	}
	if err := appendLine(path, line); err != nil {
		env.errorf("HATA: %s yazilamadi: %s\n", store.TildePath(path), err)
		return 2
	}
	defer requestSync(0)
	env.printf("✓ kural eklendi (%s): %s\n", store.TildePath(path), line)
	env.printf("  Her oturumda ~/.claude/CLAUDE.md importuyla yuklenir; bu oturumda hemen uygula.\n")
	if err := syncRuleCopy(env, g.MemoryPath); errors.Is(err, errRulesMarkup) {
		return 2
	}
	return 0
}
