package cli

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

// Note validation comes from THE one engine — the same logic `ctx validate`
// and the pre-commit hook run. It is never written twice.
func noteFindings(memory string) (count int, errs, warns []Finding, err error) {
	notes, err := store.WalkNotes(memory)
	if err != nil {
		return 0, nil, nil, err
	}
	findings, err := Check(memory, false)
	if err != nil {
		return len(notes), nil, nil, err
	}
	for _, f := range findings {
		if f.Level == "hata" {
			errs = append(errs, f)
		} else {
			warns = append(warns, f)
		}
	}
	return len(notes), errs, warns, nil
}

// Doctor reports on the INSTALLATION rather than the notes: is the manifest
// where it should be, does it point at a reachable memory, is the always-loaded
// map still fresh.
//
// Warnings deliberately do NOT affect the exit code. A health check that goes
// red for something nobody is going to fix stops being read at all, and the one
// real failure then goes unnoticed with it.
func Doctor(env Env, repo string) int {
	failed := 0
	check := func(ok bool, text string) {
		mark := "✗ "
		if ok {
			mark = "✓ "
		}
		env.printf("%s%s\n", mark, text)
		if !ok {
			failed = 1
		}
	}

	start := repo
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			env.printf("✗ calisma dizini okunamadi: %s\n", err)
			return 1
		}
		start = wd
	}
	if ctx, err := store.LoadContext(start); err == nil && ctx.Layer == store.LayerProject && ctx.ManifestPath == "" {
		return doctorProject(env, ctx)
	}
	manifestPath := store.FindManifest(start)
	if g, ok := store.GlobalContext(); ok {
		legacy := ""
		if manifestPath != "" {
			if data, err := store.ReadManifest(manifestPath); err == nil &&
				strings.EqualFold(store.MemoryPathFor(manifestPath, data.Str("memory_path")), g.MemoryPath) {
				legacy = manifestPath
			}
		}
		if manifestPath == "" || legacy != "" {
			return doctorGlobal(env, g, legacy)
		}
	}
	if manifestPath == "" {
		check(false, "context.yaml bulundu (None)")
		return 1
	}
	check(true, "context.yaml bulundu ("+manifestPath+")")

	data, err := store.ReadManifest(manifestPath)
	if err != nil {
		env.printf("✗ context.yaml okunamadi: %s\n", err)
		return 1
	}
	for _, field := range []string{"project", "memory_path"} {
		check(data.Truthy(field), "context.yaml · "+field+": "+data.Repr(field))
	}
	// The repo's scope is judged by THE rule search uses (store.RepoScope):
	// `scope`, falling back to the retired `role`. Doctor demanding `role` made
	// every fresh init — whose template writes `scope` — fail its own check.
	if len(data.List("scope")) == 0 && data.Truthy("role") {
		check(true, "context.yaml · role: "+data.Repr("role")+" (emekli alan; yerine scope)")
	} else {
		check(len(store.RepoScope(data)) > 0, "context.yaml · scope: "+data.Repr("scope"))
	}

	memory := store.ManifestMemory(manifestPath, data)
	info, err := os.Stat(memory)
	isDir := err == nil && info.IsDir()
	check(isDir, "memory_path erisilebilir ("+memory+")")
	readme, err := os.Stat(filepath.Join(memory, "README.md"))
	check(err == nil && !readme.IsDir(), "memory/README.md var")

	// Note validation comes from THE one engine — the same logic `ctx validate`
	// and the pre-commit hook run. It is never written twice.
	count := 0
	var errs, warns []Finding
	validated := true
	if isDir {
		var verr error
		count, errs, warns, verr = noteFindings(memory)
		if verr != nil {
			validated = false
			check(false, "notlar dogrulanamadi: "+verr.Error())
		}
	}
	if validated {
		summary := itoa(count) + " not yapisal dogrulamadan gecti"
		if len(errs) > 0 {
			summary += " — " + itoa(len(errs)) + " HATA"
		}
		check(len(errs) == 0, summary)
		for i, f := range errs {
			if i == 5 {
				env.printf("    (+%d hata daha — 'ctx validate' ile tamamini gor)\n", len(errs)-5)
				break
			}
			env.printf("    ✗ %s · %s\n", f.Path, f.Msg)
		}
	}

	openFile, err := os.Stat(filepath.Join(memory, "tasks", "OPEN.md"))
	check(err == nil && !openFile.IsDir(), "tasks/OPEN.md var")
	current, err := os.Stat(filepath.Join(memory, "sessions", "CURRENT.md"))
	check(err == nil && !current.IsDir(), "sessions/CURRENT.md var")

	// Is the compiled binary STALE? The wrapper prefers it SILENTLY, which
	// makes this the installation's quietest failure mode: edit a source,
	// forget to rebuild, and every command keeps running the old code — the
	// output looks right, it is merely the wrong version. This is the one place
	// that can say so.
	warns = append(warns, liveReport(env)...)
	for _, line := range staleBinary() {
		warns = append(warns, Finding{"uyari", "bin/ctx", line})
	}
	if isDir && !pendingIgnored(memory) {
		warns = append(warns, pendingIgnoreWarning)
	}

	// A stale block means the harness-less tools (Codex/Cursor) are reading an
	// out-of-date corpus. Warning level only.
	if isDir {
		ctx := store.Context{ManifestPath: manifestPath, Data: data, MemoryPath: memory}
		if body, err := IndexBody(ctx, false); err == nil {
			for _, target := range IndexTargets(ctx) {
				raw, err := os.ReadFile(target)
				if err != nil {
					msg := "index hedefi yok"
					if generatedTarget(ctx, target, err) {
						msg = "uretilmis harita dosyasi yok — `ctx index --write` uretir"
					}
					warns = append(warns, Finding{"uyari", target, msg})
					continue
				}
				text := string(raw)
				updated, ok := replaceBlock(text, body)
				switch {
				case !ok:
					warns = append(warns, Finding{"uyari", filepath.Base(target),
						"ctx:index isareti yok — blok kurulmamis"})
				case updated != text:
					warns = append(warns, Finding{"uyari", filepath.Base(target),
						"index blogu bayat — `ctx index --write`"})
				}
			}
		}
	}

	if !autoIndexOn(data) {
		warns = append(warns, Finding{"uyari", "context.yaml",
			"otomatik harita kapalı (auto_index: false) — oturumlar haritasız açılır"})
	}

	// Tüketici kaydı bakımı: ölü girdi tazelenmeyen repo demek, kayıtsız repo
	// listeye hiç girmemiş demek. İkisi de uyarı — çıkış kodunu etkilemez.
	if isDir {
		ctx := store.Context{ManifestPath: manifestPath, Data: data, MemoryPath: memory}
		for _, dead := range deadConsumerEntries(ctx) {
			warns = append(warns, Finding{"uyari", "ctx.yaml",
				"consumers girdisi çözülemedi: " + dead + " — liste hafızaya göreli olmalı"})
		}
		for _, m := range undiscoveredConsumers(ctx) {
			warns = append(warns, Finding{"uyari", filepath.Base(filepath.Dir(m)),
				"hafızayı okuyor ama consumers listesinde yok — haritası tazelenmiyor " +
					"(`ctx bootstrap` ile kaydet)"})
		}
	}

	if len(warns) > 0 {
		env.printf("\n%d uyari (cikis kodunu etkilemez):\n", len(warns))
		for i, w := range warns {
			if i == 8 {
				env.printf("  (+%d uyari daha)\n", len(warns)-8)
				break
			}
			env.printf("  ⚠ %s · %s\n", w.Path, w.Msg)
		}
	}
	doctorShared(env)
	return failed
}

// doctorGlobal audits the global layer when it is the primary one: no
// manifest, so no scope/consumer/map-file checks — config, memory, structure.
func doctorGlobal(env Env, g store.Context, legacy string) int {
	failed := 0
	check := func(ok bool, text string) {
		mark := "✗ "
		if ok {
			mark = "✓ "
		}
		env.printf("%s%s\n", mark, text)
		if !ok {
			failed = 1
		}
	}
	source := store.TildePath(store.GlobalConfigPath())
	if v, ok := os.LookupEnv("CTX_GLOBAL"); ok && strings.TrimSpace(v) != "" {
		source = "CTX_GLOBAL"
	}
	check(true, "genel katman ("+source+") → "+store.TildePath(g.MemoryPath))
	check(g.Personal, "ctx.yaml · kind: personal")
	readme, err := os.Stat(filepath.Join(g.MemoryPath, "README.md"))
	check(err == nil && !readme.IsDir(), "memory/README.md var")

	count, errs, warns, verr := noteFindings(g.MemoryPath)
	if verr != nil {
		check(false, "notlar dogrulanamadi: "+verr.Error())
	} else {
		summary := itoa(count) + " not yapisal dogrulamadan gecti"
		if len(errs) > 0 {
			summary += " — " + itoa(len(errs)) + " HATA"
		}
		check(len(errs) == 0, summary)
		for i, f := range errs {
			if i == 5 {
				env.printf("    (+%d hata daha — 'ctx validate' ile tamamini gor)\n", len(errs)-5)
				break
			}
			env.printf("    ✗ %s · %s\n", f.Path, f.Msg)
		}
	}
	openFile, err := os.Stat(filepath.Join(g.MemoryPath, "tasks", "OPEN.md"))
	check(err == nil && !openFile.IsDir(), "tasks/OPEN.md var")
	current, err := os.Stat(filepath.Join(g.MemoryPath, "sessions", "CURRENT.md"))
	check(err == nil && !current.IsDir(), "sessions/CURRENT.md var")

	warns = append(warns, liveReport(env)...)
	for _, line := range staleBinary() {
		warns = append(warns, Finding{"uyari", "bin/ctx", line})
	}
	if !pendingIgnored(g.MemoryPath) {
		warns = append(warns, pendingIgnoreWarning)
	}
	if legacy != "" {
		warns = append(warns, Finding{"uyari", store.TildePath(legacy),
			"genel hafizayi gosteren eski yedek manifest — genel katman artik config'ten " +
				"bulunuyor; bu dosya (ve yanindaki uretilmis AGENTS.md) silinebilir"})
	}
	if len(store.MemoryConfig(g.MemoryPath).List("consumers")) > 0 {
		warns = append(warns, Finding{"uyari", "ctx.yaml",
			"kisisel hafizada consumers anlamsiz — satir silinebilir"})
	}
	if !autoIndexOn(g.Data) {
		warns = append(warns, Finding{"uyari", "config.yaml",
			"otomatik harita kapalı (auto_index: false) — oturumlar haritasız açılır"})
	}
	if len(warns) > 0 {
		env.printf("\n%d uyari (cikis kodunu etkilemez):\n", len(warns))
		for i, w := range warns {
			if i == 8 {
				env.printf("  (+%d uyari daha)\n", len(warns)-8)
				break
			}
			env.printf("  ⚠ %s · %s\n", w.Path, w.Msg)
		}
	}
	doctorShared(env)
	return failed
}

var pendingIgnoreWarning = Finding{"uyari", ".gitignore",
	"sessions/.pending/ git disi degil — ham oturum dokumleri commit'lenebilir " +
		"(hafizanin .gitignore'una `sessions/.pending/` ekleyin)"}

// pendingIgnored reports whether the memory's .gitignore keeps the raw session
// digests out of git. Memories scaffolded before 2026-11-25 had no .gitignore.
//
// In a git repository git itself answers (`check-ignore`), so the rule that
// decides is the rule git will enforce. Without git the file is parsed in line
// order: a later `!` negation cancels an earlier match, and the last rule that
// matches the path or its parent directory wins.
func pendingIgnored(memory string) bool {
	memory = brain.Physical(memory)
	probes := []string{flushDir + "/ctx-probe.md"}
	if entries, err := os.ReadDir(filepath.Join(memory, filepath.FromSlash(flushDir))); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				probes = append(probes, flushDir+"/"+entry.Name())
			}
		}
	}
	_, gitDirErr := os.Stat(filepath.Join(memory, ".git"))
	hasGitDir := gitDirErr == nil
	gitDecided := true
	for _, rel := range probes {
		err := exec.Command("git", "-C", memory, "check-ignore", "-q", "--", rel).Run()
		if err == nil {
			continue // ignored
		}
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return false // not ignored
		}
		gitDecided = false
		break
	}
	if gitDecided {
		return true
	}
	if hasGitDir {
		// git var ama cevap veremedi: belirsizlikte "ignored" deme.
		return false
	}
	raw, err := os.ReadFile(filepath.Join(memory, ".gitignore"))
	if err != nil {
		return false
	}
	return gitignoreIgnoresPending(string(raw))
}

func gitignorePatternMatches(pat, target string) bool {
	if pat == target || strings.HasPrefix(target, pat+"/") {
		return true
	}
	ancestor := ""
	for _, seg := range strings.Split(target, "/") {
		if ancestor == "" {
			ancestor = seg
		} else {
			ancestor += "/" + seg
		}
		if ok, err := path.Match(pat, ancestor); err == nil && ok {
			return true
		}
		if !strings.Contains(pat, "/") {
			if ok, err := path.Match(pat, seg); err == nil && ok {
				return true
			}
		}
	}
	return false
}

// pendingPatternOverlaps reports whether a negation rule can unignore files
// under sessions/.pending (prefix, glob or basename wildcard); the fallback
// must stay conservative.
func pendingPatternOverlaps(pat string) bool {
	const dir = "sessions/.pending"
	if pat == "" {
		return false
	}
	// Taban-adi deseni (`!*.md`, `!raw.md`) her derinlikte uygulanir: .pending
	// altindaki bir dosyayi da acabilir.
	if !strings.Contains(pat, "/") {
		return true
	}
	if strings.HasPrefix(pat, dir) || strings.HasPrefix(pat, ".pending/") || pat == ".pending" {
		return true
	}
	for _, form := range []string{pat, strings.TrimPrefix(pat, "sessions/")} {
		for strings.HasPrefix(form, "**/") {
			form = strings.TrimPrefix(form, "**/")
		}
		if form == "" {
			continue
		}
		for _, probe := range []string{dir, ".pending"} {
			if ok, err := path.Match(form, probe); err == nil && ok {
				return true
			}
		}
		if gitignorePatternMatches(form, dir+"/ctx-probe.md") {
			return true
		}
	}
	return false
}

func gitignoreIgnoresPending(raw string) bool {
	const target = "sessions/.pending/ctx-probe.md"
	ignored := false
	for _, line := range strings.Split(normalizeNewlines(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		neg := strings.HasPrefix(line, "!")
		if neg {
			line = strings.TrimSpace(strings.TrimPrefix(line, "!"))
		}
		pat := strings.TrimPrefix(strings.Trim(line, "/"), "./")
		if pat == "" {
			continue
		}
		if neg && pendingPatternOverlaps(pat) {
			return false
		}
		if gitignorePatternMatches(pat, target) {
			ignored = !neg
		}
	}
	return ignored
}

// binName is the checkout build's file name on this platform.
func binName() string {
	if runtime.GOOS == "windows" {
		return "ctx.exe"
	}
	return "ctx.bin"
}

// liveReport prints which build is live and when it was last checked. Updates
// run silently, so this is where a failing one becomes visible.
func liveReport(env Env) []Finding {
	live := update.LiveInstalled()
	if live == "" {
		return []Finding{{"uyari", "ctx", "canli kurulum yok, otomatik guncellenmez — `ctx install`"}}
	}
	name := store.TildePath(live)
	var warns []Finding
	build, err := update.Probe(context.Background(), live)
	if err != nil {
		warns = append(warns, Finding{"uyari", name, squeeze(err.Error()) + " — `ctx install`"})
	} else {
		state := update.LastState()
		checked := "henuz yok"
		if !state.LastSuccess.IsZero() {
			checked = state.LastSuccess.Local().Format("2006-01-02 15:04")
		}
		if update.Disabled() {
			checked += " (CTX_NO_UPDATE: otomatik guncelleme kapali)"
		}
		env.printf("✓ canli ctx: %s — son basarili guncelleme denetimi: %s\n", build, checked)
		if state.LastError != "" {
			warns = append(warns, Finding{"uyari", name, "son guncelleme denemesi basarisiz (" +
				state.LastAttempt.Local().Format("2006-01-02 15:04") + "): " + squeeze(state.LastError)})
		}
	}
	return warns
}

// staleBinary reports whether the compiled ctx is older than its sources.
//
// The install location is fixed (~/.agent-context) rather than derived from the
// running executable: doctor audits the INSTALLATION, not whichever binary
// happens to be running, and the two implementations must give the same answer.
// With a live install the wrapper no longer runs the checkout's binary, so its
// age does not matter.
func staleBinary() []string {
	if update.LiveInstalled() != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	root := filepath.Join(home, ".agent-context")

	var binary string
	for _, name := range []string{"ctx.exe", "ctx.bin"} {
		p := filepath.Join(root, "bin", name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			binary = p
			break
		}
	}
	if binary == "" {
		return nil // no binary: there is nothing to be stale
	}
	info, err := os.Stat(binary)
	if err != nil {
		return nil
	}
	built := info.ModTime()

	var newer []string
	consider := func(path string) {
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || !st.ModTime().After(built) {
			return
		}
		if rel, err := filepath.Rel(root, path); err == nil {
			newer = append(newer, filepath.ToSlash(rel))
		}
	}
	consider(filepath.Join(root, "go.mod"))
	consider(filepath.Join(root, "embed.go"))
	filepath.WalkDir(filepath.Join(root, "go"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() &&
			strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			consider(path)
		}
		return nil
	})
	// Templates are EMBEDDED, so editing one without rebuilding is exactly as
	// stale as editing code.
	filepath.WalkDir(filepath.Join(root, "templates"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			consider(path)
		}
		return nil
	})
	if len(newer) == 0 {
		return nil
	}

	sort.Strings(newer)
	sample := strings.Join(newer[:min(3, len(newer))], ", ")
	if len(newer) > 3 {
		sample += " (+" + itoa(len(newer)-3) + ")"
	}
	return []string{"derlenmis ctx BAYAT — " + itoa(len(newer)) +
		" kaynak daha yeni (" + sample + "); `go build -o bin/" + binName() + " ./go/cmd/ctx`"}
}
