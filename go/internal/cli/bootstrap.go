package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/jsonx"
	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

// BootstrapOptions mirrors the Python `ctx bootstrap` flags.
type BootstrapOptions struct {
	InitOptions
	Dry bool // --dry-run (eski ad: --kuru)
}

// hookEntry is one SessionStart hook.
//
// legacyScript is kept for MIGRATION only: before 2026-08-13 the hooks were two
// Python files registered as `python ".../ctx_index.py"`. The registration now
// calls the ctx wrapper directly, but an old entry has to be recognised and
// updated IN PLACE — otherwise the same hook would run twice.
type hookEntry struct {
	event        string
	name         string
	legacyScript string
	message      string
	timeout      int
	matcher      string // tool-name filter; "" = the event's first group
}

var hookEntries = []hookEntry{
	{"SessionStart", "capture-check", "ctx_capture_check.py", "Capture karari kontrol ediliyor...", 20, ""},
	{"SessionStart", "index", "ctx_index.py", "Hafiza haritasi yukleniyor...", 20, ""},
	// Close and compaction: the session digest is dropped to disk. The model
	// has to remember nothing — MECHANISM, not discipline. The transcript path
	// arrives on stdin and no model is called, so it returns fast.
	{"SessionEnd", "flush --tool claude --reason sessionend", "", "Oturum dokumu kaydediliyor...", 15, ""},
	{"PreCompact", "flush --tool claude --reason precompact", "", "Oturum dokumu kaydediliyor...", 15, ""},
	// A file the agent reads or edits brings the notes that name it. Only the
	// file tools: a matcher-less PostToolUse would spawn ctx on every Bash call.
	{"PostToolUse", "recall", "", "Hafiza taraniyor...", 10, recallMatcher},
	// Silent unless the user asks a continuity question; then the identity
	// package of the personal layer comes in (paid only when asked).
	{"UserPromptSubmit", "prompt", "", "", 10, ""},
	// Sends the shared memory from time to time: a session may stay open for days.
	{"Stop", "sync", "", "", 10, ""},
}

const recallMatcher = "Read|Edit|MultiEdit|Write|NotebookEdit"

// legacyPreCommit is the exact pre-marker hook template (HEAD before the
// `# ctx-owned: pre-commit v1` line and the wrapper comment update). Ownership
// is proven by content equality with this constant, never by substring
// heuristics: a user hook that merely mentions the words is theirs.
const legacyPreCommit = "#!/bin/sh\n" +
	"# Hafiza deposu pre-commit — bilgi-kalitesi kapisi.\n" +
	"#\n" +
	"# Dogrulama mantigi BURADA YASAMAZ: tek motor `ctx validate`'tir; bu kanca\n" +
	"# yalnizca onu cagirir. Ayni motoru `ctx doctor` da kullanir.\n" +
	"#\n" +
	"# Git = kalicilik kapisi · ctx validate = bilgi-kalitesi kapisi.\n" +
	"# Bu kanca yalnizca ikincisini commit anina baglar; working tree'deki bozuk\n" +
	"# notu yakalamaz — onun icin `ctx validate` elle ya da doctor uzerinden kosar.\n" +
	"#\n" +
	"# Kurulum: git config core.hooksPath .githooks\n" +
	"# Atlatma (bilerek): git commit --no-verify\n" +
	"\n" +
	"# Aracin KENDISI cagrilir, implementasyonu DEGIL: `bin/ctx` sarmalayicisi once\n" +
	"# derlenmis binary'yi, yoksa Python'u secer. Boylece bu kanca, Go gecisi\n" +
	"# bitip Python emekliye ayrildiginda degismek zorunda kalmaz.\n" +
	"CTX=\"$HOME/.agent-context/bin/ctx\"\n" +
	"\n" +
	"if [ ! -x \"$CTX\" ] && [ ! -f \"$CTX\" ]; then\n" +
	"  echo \"pre-commit: ctx bulunamadi ($CTX) — dogrulama ATLANDI.\" >&2\n" +
	"  exit 0\n" +
	"fi\n" +
	"\n" +
	"echo \"pre-commit: ctx validate --full koşuyor...\"\n" +
	"if ! sh \"$CTX\" validate --full --memory \"$(git rev-parse --show-toplevel)\"; then\n" +
	"  echo \"\" >&2\n" +
	"  echo \"pre-commit: HATA bulundu, commit durduruldu.\" >&2\n" +
	"  echo \"  Duzelt ve tekrar dene; bilerek atlamak icin: git commit --no-verify\" >&2\n" +
	"  exit 1\n" +
	"fi\n" +
	"\n" +
	"# Not ekleyip/silip elle commit edildiginde tuketici repolardaki her-zaman-yuklu\n" +
	"# harita bayatlar (ajan yolunda bunu `ctx close --note` otomatik tazeler). Bu kanca\n" +
	"# tuketicileri BILMEZ — yalnizca hatirlatir; kontrol `ctx doctor`da.\n" +
	"if git diff --cached --name-only | grep -qE '\\.md$'; then\n" +
	"  echo \"pre-commit: not degisti — tuketici repoda 'ctx index --write' calistirmayi unutma.\"\n" +
	"fi\n" +
	"\n" +
	"exit 0\n"

// ctxWrapper is the path hooks call: the live install when there is one,
// otherwise the checkout's wrapper (bin/ctx), which finds a compiled binary.
func ctxWrapper() string {
	if live := update.LiveCommand(); live != "" {
		return live
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".agent-context", "bin", "ctx")
	}
	return filepath.Join(home, ".agent-context", "bin", "ctx")
}

func hookCommand(name string) string {
	return `"` + ctxWrapper() + `" hook ` + name
}

// hasShellMeta reports whether s composes more than one shell command or can
// expand/execute something. A hook command we own is always one simple command.
func hasShellMeta(s string) bool {
	return strings.ContainsAny(s, ";&|<>$`()\n\r")
}

// firstCommandToken returns the first whitespace-delimited token (quoted or
// bare) and the remainder of the command. Unbalanced quotes are rejected.
func firstCommandToken(cmd string) (tok, rest string, ok bool) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "", "", false
	}
	if cmd[0] == '"' || cmd[0] == '\'' {
		q := cmd[0]
		end := strings.IndexByte(cmd[1:], q)
		if end < 0 {
			return "", "", false
		}
		return cmd[1 : 1+end], strings.TrimSpace(cmd[2+end:]), true
	}
	idx := strings.IndexAny(cmd, " 	")
	if idx < 0 {
		return cmd, "", true
	}
	return cmd[:idx], strings.TrimSpace(cmd[idx:]), true
}

// isCtxWrapperPath checks the EXACT shape of our paths: the cleaned components
// must end in `.agent-context/bin/ctx` (or ctx.bat), or in the live
// install's `agent-memory/bin/ctx` (or ctx.exe). A suffix check would accept
// `fake.agent-context/bin/ctx`, which is somebody else's tool.
func isCtxWrapperPath(p string) bool {
	if p == "" || strings.ContainsAny(p, `"'`) {
		return false
	}
	cleaned := path.Clean(strings.ReplaceAll(p, `\`, `/`))
	parts := strings.Split(strings.ToLower(cleaned), "/")
	if len(parts) < 3 {
		return false
	}
	n := len(parts)
	if parts[n-2] != "bin" {
		return false
	}
	switch parts[n-3] {
	case ".agent-context":
		return parts[n-1] == "ctx" || parts[n-1] == "ctx.bat"
	case update.AppDir:
		return parts[n-1] == update.BinaryName || parts[n-1] == update.BinaryName+".exe"
	}
	return false
}

// ourHookCommand distinguishes OUR registration from a foreign command that
// merely mentions "hook <root>" (e.g. `mytool hook index --custom`). The shape
// is ONE simple command: a quoted or bare path that isCtxWrapperPath
// accepts, then `hook <root>`, then only our known
// `--flag value` pairs. Shell meta characters anywhere reject the match.
func ourHookCommand(cmd, root string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || hasShellMeta(cmd) {
		return false
	}
	wrapper, rest, ok := firstCommandToken(cmd)
	if !ok || !isCtxWrapperPath(wrapper) {
		return false
	}
	fields := strings.Fields(rest)
	if len(fields) < 2 || fields[0] != "hook" || fields[1] != root {
		return false
	}
	// Flags our hook entries have ever carried. The Turkish pair is kept for
	// migration: old entries must be recognised and rewritten in place.
	knownFlags := map[string]bool{
		"--repo": true, "--tool": true, "--reason": true, "--transcript": true,
		"--arac": true, "--sebep": true,
	}
	for i := 2; i < len(fields); i += 2 {
		if !knownFlags[fields[i]] || i+1 >= len(fields) {
			return false
		}
		if strings.HasPrefix(fields[i+1], "--") {
			return false
		}
	}
	return true
}

// splitSimpleCommand tokenises one simple command, honouring single/double
// quotes. Unbalanced quotes yield nil.
func splitSimpleCommand(s string) []string {
	var tokens []string
	var b strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				b.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case ' ', '	':
			if b.Len() > 0 {
				tokens = append(tokens, b.String())
				b.Reset()
			}
		default:
			b.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil
	}
	if b.Len() > 0 {
		tokens = append(tokens, b.String())
	}
	return tokens
}

// legacyHookCommand recognises the pre-2026-08-13 registration:
// `python "<path>/ctx_index.py"`. It requires a python interpreter as the first
// token, the first positional argument (after python flags) to be the legacy
// script, and only our known flags after it. Merely mentioning ctx_index.py as
// an option value of a foreign command (e.g. `python mytool.py --config
// ctx_index.py`) is NOT ours.
func legacyHookCommand(cmd, script string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || hasShellMeta(cmd) {
		return false
	}
	tokens := splitSimpleCommand(cmd)
	if len(tokens) < 2 {
		return false
	}
	interp := strings.ToLower(path.Base(strings.ReplaceAll(tokens[0], `\`, `/`)))
	interp = strings.TrimSuffix(interp, ".exe")
	isPython := interp == "python" || interp == "python3" || interp == "py"
	if strings.HasPrefix(interp, "python3.") && len(interp) > len("python3.") {
		isPython = true
	}
	if !isPython {
		return false
	}
	args := tokens[1:]
	i := 0
	for i < len(args) {
		switch args[i] {
		case "-u", "-B", "-E", "-s", "-S", "-O", "-OO":
			i++
		case "-W", "-X":
			if i+1 >= len(args) {
				return false
			}
			i += 2
		default:
			if strings.HasPrefix(args[i], "-") {
				return false
			}
			goto scriptFound
		}
	}
	return false
scriptFound:
	cleaned := path.Clean(strings.ReplaceAll(args[i], `\`, `/`))
	if path.Base(cleaned) != script {
		return false
	}
	rest := args[i+1:]
	knownFlags := map[string]bool{
		"--repo": true, "--tool": true, "--reason": true, "--transcript": true,
	}
	for j := 0; j < len(rest); j += 2 {
		if !knownFlags[rest[j]] || j+1 >= len(rest) || strings.HasPrefix(rest[j+1], "--") {
			return false
		}
	}
	return true
}

// Bootstrap sets a new project up in one command.
//
// The design promise is IDEMPOTENT and NON-DESTRUCTIVE: no existing file is
// overwritten (settings.json only gains the entry it is missing), and a second
// run prints "all current". --dry-run shows what it would do and writes nothing.
func Bootstrap(env Env, opts BootstrapOptions) int {
	write := !opts.Dry
	if opts.Dry {
		env.printf("KURU KOSUM — hicbir dosya yazilmayacak\n\n")
	}

	cwd, err := os.Getwd()
	if err != nil {
		env.errorf("HATA: calisma dizini okunamadi: %s\n", err)
		return 2
	}
	env.printf("proje kokku: %s\n", cwd)

	memoryRel := memoryRelPath(cwd, opts.InitOptions)
	memory := memoryRel
	if !filepath.IsAbs(memory) {
		memory = filepath.Join(cwd, filepath.FromSlash(memoryRel))
	}
	if abs, err := filepath.Abs(memory); err == nil {
		memory = abs
	}

	env.printf("\n[1/4] hafiza + adapter\n")
	if write {
		if code := Init(env, opts.InitOptions); code != 0 {
			return code
		}
	} else {
		env.printf("  ctx init -> %s + context.yaml + AGENTS.md + CLAUDE.md + skill'ler (.agents/skills + .claude/skills)\n", memory)
		if entry, status, _ := ensureGitignored(cwd, memoryRel, false); status == "olusturuldu" || status == "eklendi" {
			env.printf("  .gitignore -> %s\n", entry)
		} else if status == "symlink" {
			env.printf("  ! .gitignore symlink — DOKUNULMADI\n")
		}
		created, skipped, _ := syncSkills(cwd, false, opts.UpdateSkills)
		for _, line := range created {
			env.printf("  olusturulacak: %s\n", line)
		}
		for _, line := range skipped {
			env.printf("  atlanacak    : %s\n", line)
		}
	}

	// 1b) bu repo hafızanın consumers listesine kaydolur — liste elle tutulursa
	// yeni repo unutulur ve haritası sessizce bayatlar.
	for _, line := range registerConsumer(memory, cwd, write) {
		env.printf("   %s\n", line)
	}

	env.printf("\n[2/4] SessionStart kancalari\n")
	hooksReport, hooksFailed := installHooks(write)
	for _, line := range hooksReport {
		env.printf("   %s\n", line)
	}

	env.printf("\n[3/4] kalite kapisi (pre-commit)\n")
	gateReport, gateFailed := installQualityGate(memory, write)
	for _, line := range gateReport {
		env.printf("   %s\n", line)
	}
	installFailed := hooksFailed || gateFailed

	env.printf("\n[4/4] harita + saglik\n")
	if opts.Dry {
		env.printf("   (kuru kosum — index/doctor atlandi)\n")
		if installFailed {
			return 1
		}
		return 0
	}
	// The block is written even for an EMPTY corpus: the markers should be in
	// the consumer files from the start, so there is somewhere to refresh when
	// the first note appears.
	Index(env, IndexOptions{Write: true})
	code := Doctor(env, "")

	env.printf("\nKALAN ELLE ADIM:\n")
	env.printf("  · hafiza reposu icin uzak depo (gh repo create <ad>-memory --private) — PII taramasi sonrasi\n")
	env.printf("  · `ctx` PATH'te degilse: bin/ dizinini PATH'e ekleyin\n")
	if installFailed {
		return 1
	}
	return code
}

// claudeDir is the harness's own config directory.
func claudeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".claude"
	}
	return filepath.Join(home, ".claude")
}

// installHooks copies the SessionStart hooks and REGISTERS them.
//
// Two separate things: copying the file (easy) and telling the harness about it
// (the actual work). settings.json carries the user's OWN settings — it is
// never overwritten, only the missing entry is added, so a second run changes
// nothing at all.
func installHooks(write bool) ([]string, bool) {
	var report []string
	failed := false
	settingsPath := filepath.Join(claudeDir(), "settings.json")
	if write {
		if err := os.MkdirAll(claudeDir(), 0o755); err != nil {
			report = append(report, "! "+claudeDir()+" dizini olusturulamadi: "+err.Error())
			failed = true
		}
	}
	settings := jsonx.NewObject()
	if raw, err := os.ReadFile(settingsPath); err == nil {
		parsed, err := jsonx.Parse(raw)
		if err != nil {
			return append(report, "! settings.json okunamadi ("+err.Error()+
				") — hook KAYDEDILMEDI, elle ekleyin"), true
		}
		settings = parsed
	} else if !os.IsNotExist(err) {
		// An unreadable settings.json is NOT an empty one: starting from a
		// fresh object and writing it would erase every setting the user has.
		return append(report, "! settings.json okunamadi ("+err.Error()+
			") — hook KAYDEDILMEDI, elle ekleyin"), true
	}

	command := func(item any) (*jsonx.Object, string) {
		entry, ok := item.(*jsonx.Object)
		if !ok {
			return nil, ""
		}
		if cmd, ok := entry.Get("command"); ok {
			if s, ok := cmd.(string); ok {
				return entry, s
			}
		}
		return entry, ""
	}

	strictFailure := func(event string) ([]string, bool) {
		report = append(report, "! settings.json ("+event+
			" bicimi beklenmedik) — hook KAYDEDILMEDI, elle ekleyin")
		return report, true
	}

	// Every group in an event bucket must be an object carrying a "hooks"
	// key whose value is an array. Validate BEFORE mutating: `SessionStart:
	// [{"matcher":"resume"}]` (no hooks field) or `[42]` used to be skipped
	// over and have a new group appended beside it.
	validBucket := func(bucket []any) bool {
		for _, item := range bucket {
			g, ok := item.(*jsonx.Object)
			if !ok {
				return false
			}
			h, exists := g.Get("hooks")
			if !exists {
				return false
			}
			if _, ok := h.([]any); !ok {
				return false
			}
		}
		return true
	}

	changed := false
	for _, event := range []string{"SessionStart", "SessionEnd"} {
		if dropOldSync(settings, event) {
			changed = true
			report = append(report, "- settings.json["+event+"]: eski sync.sh kaldirildi")
		}
	}
	for _, hook := range hookEntries {
		hooksObj, err := settings.ObjectStrict("hooks")
		if err != nil {
			return strictFailure(hook.event)
		}
		bucket, err := hooksObj.ArrayStrict(hook.event)
		if err != nil || !validBucket(bucket) {
			return strictFailure(hook.event)
		}
		at := -1
		if hook.matcher != "" {
			// A matcher hook lives in its OWN group: the user's groups for
			// other tools are never touched.
			for i, item := range bucket {
				if g, ok := item.(*jsonx.Object); ok {
					if m, _ := g.Get("matcher"); m == hook.matcher {
						at = i
						break
					}
				}
			}
			if at < 0 {
				g := jsonx.NewObject()
				g.Set("matcher", hook.matcher)
				g.Set("hooks", []any{})
				bucket = append(bucket, g)
				at = len(bucket) - 1
			}
		} else {
			// A matcher-less hook must NOT land in whatever group happens to
			// be first: that group may filter by a matcher ("resume", the
			// user's tool) and then our hook would never run where expected.
			for i, item := range bucket {
				g, ok := item.(*jsonx.Object)
				if !ok {
					continue
				}
				m, ok := g.Get("matcher")
				if !ok {
					at = i
					break
				}
				if s, ok := m.(string); ok && s == "" {
					at = i
					break
				}
			}
			if at < 0 {
				g := jsonx.NewObject()
				g.Set("hooks", []any{})
				bucket = append(bucket, g)
				at = len(bucket) - 1
			}
		}
		group, ok := bucket[at].(*jsonx.Object)
		if !ok {
			return strictFailure(hook.event)
		}
		list, err := group.ArrayStrict("hooks")
		if err != nil {
			return strictFailure(hook.event)
		}
		want := hookCommand(hook.name)
		// Matching looks at the hook name's FIRST WORD; the flags after it
		// (`--tool ...`) can change later, and when they do the entry must be
		// updated IN PLACE, never appended a second time.
		root := strings.Fields(hook.name)[0]
		matches := func(cmd string) bool {
			if ourHookCommand(cmd, root) {
				return true
			}
			return hook.legacyScript != "" && legacyHookCommand(cmd, hook.legacyScript)
		}

		var found *jsonx.Object
		var current string
		targetIdx := -1
		for i, item := range list {
			entry, cmd := command(item)
			if entry == nil {
				continue
			}
			if matches(cmd) {
				found, current, targetIdx = entry, cmd, i
				break
			}
		}

		// Older versions put a matcher-less registration into the first group
		// (e.g. one filtered by "resume"). Search EVERY group for our entry:
		// move it from the wrong group only when the target has none. An extra
		// ctx entry is never deleted — two registrations may be user-visible
		// and only the user can decide which to keep.
		type wrongHit struct {
			gi    int
			index int
			entry *jsonx.Object
			cmd   string
		}
		var hits []wrongHit
		for gi := range bucket {
			if gi == at {
				continue
			}
			g, ok := bucket[gi].(*jsonx.Object)
			if !ok {
				continue
			}
			glist, err := g.ArrayStrict("hooks")
			if err != nil {
				continue // someone else's group with an odd shape: untouched
			}
			for hi, item := range glist {
				entry, cmd := command(item)
				if entry != nil && matches(cmd) {
					hits = append(hits, wrongHit{gi: gi, index: hi, entry: entry, cmd: cmd})
				}
			}
		}
		extraCtx := false
		if targetIdx < 0 && len(hits) > 0 {
			// Move only the first match; its fields (timeout, statusMessage,
			// etc.) travel with it. Any further match stays where it is.
			h := hits[0]
			found, current = h.entry, h.cmd
			src := bucket[h.gi].(*jsonx.Object)
			slist, err := src.ArrayStrict("hooks")
			if err == nil && h.index < len(slist) {
				kept := make([]any, 0, len(slist)-1)
				kept = append(kept, slist[:h.index]...)
				kept = append(kept, slist[h.index+1:]...)
				src.Set("hooks", kept)
			}
			extraCtx = len(hits) > 1
		} else if targetIdx >= 0 && len(hits) > 0 {
			extraCtx = true
		}
		if extraCtx {
			report = append(report, "! settings.json["+hook.event+"]: "+root+
				" matcher grubunda ikinci ctx kaydi var — elle temizleyin")
		}

		switch {
		case found == nil:
			entry := jsonx.NewObject()
			entry.Set("type", "command")
			entry.Set("command", want)
			entry.Set("shell", "bash")
			entry.Set("timeout", json.Number(itoa(hook.timeout)))
			if hook.message != "" { // a per-prompt hook shows no spinner text
				entry.Set("statusMessage", hook.message)
			}
			list = append(list, entry)
			changed = true
			report = append(report, "+ settings.json["+hook.event+"]: "+root+" eklendi")
		case targetIdx < 0:
			// Found in another group: move the entry itself so the user's
			// extra fields survive, updating the command if it is stale.
			if current != want {
				found.Set("command", want)
			}
			list = append(list, found)
			changed = true
			report = append(report, "↻ settings.json["+hook.event+"]: "+root+" tasindi")
		case current != want:
			// IN PLACE: the user's ordering and any other fields they set are
			// left exactly as they were.
			found.Set("command", want)
			changed = true
			report = append(report, "↻ settings.json["+hook.event+"]: "+root+" guncellendi")
		default:
			report = append(report, "= settings.json["+hook.event+"]: "+root+" kayitli")
		}
		group.Set("hooks", list)
		hooksObj.Set(hook.event, bucket)
	}

	if changed && write {
		if text, err := jsonx.Marshal(settings); err != nil {
			report = append(report, "! settings.json yazilamadi ("+err.Error()+
				") — hook KAYDEDILMEDI, elle ekleyin")
			failed = true
		} else if err := writeText(settingsPath, text); err != nil {
			report = append(report, "! settings.json yazilamadi ("+err.Error()+
				") — hook KAYDEDILMEDI, elle ekleyin")
			failed = true
		}
	}
	return report, failed
}

// dropOldSync removes the calls of the script `ctx hook` replaces, and a group
// left empty by that. Everything else in the event stays.
func dropOldSync(settings *jsonx.Object, event string) (dropped bool) {
	value, _ := settings.Get("hooks")
	hooks, ok := value.(*jsonx.Object)
	if !ok {
		return false
	}
	value, _ = hooks.Get(event)
	groups, _ := value.([]any)
	keep := []any{}
	for _, item := range groups {
		if group, ok := item.(*jsonx.Object); ok {
			value, _ := group.Get("hooks")
			list, _ := value.([]any)
			rest := slices.DeleteFunc(slices.Clone(list), func(h any) bool {
				entry, ok := h.(*jsonx.Object)
				if !ok {
					return false
				}
				command, _ := entry.Get("command")
				text, _ := command.(string)
				return strings.Contains(text, "/.sync/sync.sh")
			})
			if len(rest) < len(list) {
				dropped = true
				group.Set("hooks", rest)
				if len(rest) == 0 {
					continue
				}
			}
		}
		keep = append(keep, item)
	}
	if dropped {
		hooks.Set(event, keep)
	}
	return dropped
}

// installQualityGate wires the memory repo's pre-commit gate.
//
// The hook carries NO validation logic: it calls the one engine, `ctx validate`.
func installQualityGate(memory string, write bool) ([]string, bool) {
	var report []string
	failed := false
	if store.InShared(memory) {
		return append(report, "= ortak hafiza deposunun kapisi gecerli"), false
	}
	if _, err := os.Stat(filepath.Join(memory, ".git")); err != nil {
		return append(report, "! hafiza bir git reposu degil — kalite kapisi atlandi"), false
	}
	text, err := template("hooks/pre-commit")
	if err != nil {
		return append(report, "! pre-commit sablonu yok"), true
	}

	hookDir := filepath.Join(memory, ".githooks")
	target := filepath.Join(hookDir, "pre-commit")
	// Ownership is proveable in three ways: exact content equality with the
	// current template (handled above), exact content equality with the legacy
	// unmarked template, or the marker line our template carries. Anything
	// else — even a hook that merely mentions the legacy words inside a comment
	// or echo — is the user's own.
	const ownMarker = "# ctx-owned: pre-commit v1"
	owned := func(existing string) bool {
		if normalizeNewlines(existing) == normalizeNewlines(legacyPreCommit) {
			return true
		}
		for _, line := range strings.Split(existing, "\n") {
			if strings.TrimSuffix(line, "\r") == ownMarker {
				return true
			}
		}
		return false
	}
	writeHook := func() bool {
		if !write {
			report = append(report, "+ .githooks/pre-commit")
			return true
		}
		if err := os.MkdirAll(hookDir, 0o755); err != nil {
			report = append(report, "! .githooks dizini olusturulamadi: "+err.Error())
			return false
		}
		if err := writeText(target, text); err != nil {
			report = append(report, "! .githooks/pre-commit yazilamadi: "+err.Error())
			return false
		}
		report = append(report, "+ .githooks/pre-commit")
		return true
	}
	foreign := false
	existing, readErr := os.ReadFile(target)
	switch {
	case readErr == nil && normalizeNewlines(string(existing)) == normalizeNewlines(text):
		report = append(report, "= .githooks/pre-commit (guncel)")
	case readErr == nil && owned(string(existing)):
		if !writeHook() {
			failed = true
		}
	case readErr == nil:
		foreign = true
		report = append(report, "! .githooks/pre-commit mevcut (bize ait degil) — DOKUNULMADI")
	case os.IsNotExist(readErr):
		if !writeHook() {
			failed = true
		}
	default:
		foreign = true
		failed = true
		report = append(report, "! .githooks/pre-commit okunamadi ("+readErr.Error()+") — DOKUNULMADI")
	}
	// git SKIPS a hook that is not executable — with only a hint, and the
	// commit goes through. writeText creates 0644, so the PII gate had never
	// run in any memory set up by bootstrap; only yapit's, chmod'ed by hand,
	// worked (found 2026-11-25). Windows has no exec bit; git runs it there.
	if !foreign && runtime.GOOS != "windows" {
		if info, err := os.Stat(target); err == nil && info.Mode().Perm()&0o111 == 0 {
			if write {
				if err := os.Chmod(target, info.Mode().Perm()|0o755); err != nil {
					failed = true
					report = append(report, "! .githooks/pre-commit calistirilabilir yapilamadi: "+err.Error())
				} else {
					report = append(report, "+ .githooks/pre-commit calistirilabilir yapildi (git kancayi atliyordu)")
				}
			} else {
				report = append(report, "+ .githooks/pre-commit calistirilabilir yapildi (git kancayi atliyordu)")
			}
		} else if !write && os.IsNotExist(err) {
			report = append(report, "+ .githooks/pre-commit calistirilabilir")
		}
	}

	current := git(memory, "config", "--get", "core.hooksPath")
	switch {
	case current == ".githooks":
		report = append(report, "= core.hooksPath (.githooks)")
	case current != "":
		// Somebody else's hooks path: LEAVE IT. Silently repointing a repo's
		// hooks is the kind of help nobody asked for.
		report = append(report, "! core.hooksPath baska bir degerde ("+current+") — DOKUNULMADI")
	default:
		if write {
			if err := exec.Command("git", "-C", memory, "config", "core.hooksPath", ".githooks").Run(); err != nil {
				failed = true
				report = append(report, "! core.hooksPath yazilamadi: "+err.Error())
			} else {
				report = append(report, "+ core.hooksPath = .githooks")
			}
		} else {
			report = append(report, "+ core.hooksPath = .githooks")
		}
	}
	return report, failed
}

// normalizeNewlines makes the "is it already current?" check independent of
// line endings, mirroring Python's universal-newline read. Without it the
// comparison would fail forever on Windows: the file is WRITTEN in text mode
// (CRLF) and the template is read as LF, so every run would rewrite it.
func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}
