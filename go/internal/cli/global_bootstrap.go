package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// GlobalBootstrapOptions configures `ctx bootstrap --global`.
type GlobalBootstrapOptions struct {
	Memory  string // default ~/.memory
	Project string // default kisisel
	Dry     bool
}

// BootstrapGlobal sets up the global (personal) layer.
//
// Same promises as Bootstrap — idempotent, non-destructive — and one more: it
// writes NOTHING into the working directory. No AGENTS.md/CLAUDE.md (Claude
// loads CLAUDE.md from every parent directory, so a router written into $HOME
// would leak into every project session), no consumer registration, no
// .gitignore line, no skills (user-level skills shadow a project's own
// same-named skill).
func BootstrapGlobal(env Env, opts GlobalBootstrapOptions) int {
	write := !opts.Dry
	if opts.Dry {
		env.printf("KURU KOSUM — hicbir dosya yazilmayacak\n\n")
	}
	if opts.Memory == "" {
		opts.Memory = "~/.memory"
	}
	if opts.Project == "" {
		opts.Project = "kisisel"
	}
	memory, err := filepath.Abs(store.ExpandHome(filepath.FromSlash(opts.Memory)))
	if err != nil {
		env.errorf("HATA: hafiza yolu cozulemedi: %s\n", err)
		return 2
	}
	shown := store.TildePath(memory)

	env.printf("[1/4] kisisel hafiza: %s\n", shown)
	if _, err := os.Stat(memory); err != nil {
		if write {
			if err := scaffoldMemory(memory, opts.Project); err != nil {
				env.errorf("HATA: hafiza iskeleti kurulamadi: %s\n", err)
				return 2
			}
			// The project README (product, consumers, components) does not
			// describe a personal memory; a fresh one gets the personal README.
			if text, err := template("personal/README.md"); err == nil {
				writeText(filepath.Join(memory, "README.md"), text)
			}
			// git init but NO commit — same rule as Init: PII lives here and
			// the first commit is the user's call.
			exec.Command("git", "init", "--quiet", memory).Run()
		}
		env.printf("   + iskelet + git init (COMMIT YOK)\n")
	} else {
		env.printf("   = mevcut — notlara dokunulmadi\n")
		// A half-made memory (e.g. only profil/ written by hand) gets its
		// missing structure; nothing that exists is touched.
		for _, line := range completeStructure(memory, write) {
			env.printf("   %s\n", line)
		}
	}
	for _, line := range ensureConfigLines(filepath.Join(memory, store.MemoryConfigName),
		[][2]string{{"kind", "personal"}, {"project", opts.Project}, {"skip_dirs", "[" + profileDir + "]"}}, write) {
		env.printf("   %s\n", line)
	}
	// The identity package: missing files are created from the template,
	// existing ones are never touched (they are the user's own words).
	for _, file := range profileFiles {
		target := filepath.Join(memory, profileDir, file)
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if write {
			text, err := template("personal/" + profileDir + "/" + file)
			if err == nil && os.MkdirAll(filepath.Dir(target), 0o755) == nil {
				writeText(target, text)
			}
		}
		env.printf("   + %s/%s\n", profileDir, file)
	}
	// Rules ride the native instruction files (every session, every subagent).
	for _, line := range installRules(memory, write) {
		env.printf("   %s\n", line)
	}
	if !pendingIgnored(memory) {
		if write {
			appendLine(filepath.Join(memory, ".gitignore"), flushDir+"/")
		}
		env.printf("   + .gitignore: %s/\n", flushDir)
	}

	env.printf("\n[2/4] kullanici ayari: %s\n", store.TildePath(store.GlobalConfigPath()))
	if code, line := ensureGlobalConfig(memory, write); code != 0 {
		env.printf("   %s\n", line)
		return code
	} else {
		env.printf("   %s\n", line)
	}

	env.printf("\n[3/4] oturum kancalari\n")
	for _, line := range installHooks(write) {
		env.printf("   %s\n", line)
	}

	env.printf("\n[4/4] kalite kapisi (pre-commit)\n")
	for _, line := range installQualityGate(memory, write) {
		env.printf("   %s\n", line)
	}

	if opts.Dry {
		return 0
	}
	env.printf("\n")
	g, ok := store.GlobalContext()
	if !ok || !strings.EqualFold(g.MemoryPath, memory) {
		// CTX_GLOBAL in the environment overrides the config just written.
		env.printf("⚠ genel katman bu kabukta %s ile cozuluyor (CTX_GLOBAL?) — config yazildi.\n",
			store.TildePath(store.GlobalMemory()))
		return 0
	}
	return doctorGlobal(env, g, legacyHomeManifest(memory))
}

// completeStructure creates the structural files a memory needs and lacks.
func completeStructure(memory string, write bool) []string {
	var out []string
	for _, pair := range [][2]string{
		{"personal/README.md", "README.md"},
		{"memory/tasks/OPEN.md", filepath.Join("tasks", "OPEN.md")},
		{"memory/sessions/CURRENT.md", filepath.Join("sessions", "CURRENT.md")},
	} {
		target := filepath.Join(memory, pair[1])
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if write {
			text, err := template(pair[0])
			if err != nil || os.MkdirAll(filepath.Dir(target), 0o755) != nil {
				continue
			}
			writeText(target, strings.ReplaceAll(text, "{project}", store.LayerGlobal))
		}
		out = append(out, "+ "+filepath.ToSlash(pair[1]))
	}
	for _, d := range memoryFolders {
		if _, err := os.Stat(filepath.Join(memory, d)); err == nil {
			continue
		}
		if write {
			os.MkdirAll(filepath.Join(memory, d), 0o755)
			os.WriteFile(filepath.Join(memory, d, ".gitkeep"), nil, 0o644)
		}
		out = append(out, "+ "+d+"/")
	}
	if _, err := os.Stat(filepath.Join(memory, ".git")); err != nil {
		if write {
			exec.Command("git", "init", "--quiet", memory).Run()
		}
		out = append(out, "+ git init (COMMIT YOK)")
	}
	return out
}

// ensureGlobalConfig writes `global_memory:` into the user config. An existing
// config naming ANOTHER memory is not overwritten: two personal memories is a
// decision for the user, not for an installer.
func ensureGlobalConfig(memory string, write bool) (int, string) {
	path := store.GlobalConfigPath()
	if path == "" {
		return 2, "HATA: ev dizini bulunamadi"
	}
	want := store.TildePath(memory)
	if cfg, err := store.ReadManifest(path); err == nil {
		have := cfg.Str("global_memory")
		switch {
		case have == "":
			if write {
				if err := appendLine(path, "global_memory: "+want); err != nil {
					return 2, "HATA: " + err.Error()
				}
			}
			return 0, "+ global_memory: " + want
		case strings.EqualFold(filepath.Clean(store.ExpandHome(filepath.FromSlash(have))), memory):
			return 0, "= global_memory: " + have
		default:
			return 1, "! global_memory zaten baska bir hafizayi gosteriyor (" + have +
				") — dokunulmadi; degistirmek icin dosyayi elle duzenleyin"
		}
	}
	if write {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return 2, "HATA: " + err.Error()
		}
		text := "# agent-context kullanici ayarlari (ctx bootstrap --global yazdi)\n" +
			"global_memory: " + want + "\n" +
			"# index_budget: 2000     # proje oturumunda kisisel haritanin tavani (karakter)\n" +
			"# index_style: adlar     # proje oturumunda varsayilan: yalniz dosya adlari\n" +
			"# auto_index: false      # kisisel haritayi hic enjekte etme\n" +
			"# auto_recall: false     # dokunulan makine dosyasini anan notu getirme\n"
		if err := writeText(path, text); err != nil {
			return 2, "HATA: " + err.Error()
		}
	}
	return 0, "+ olusturuldu (global_memory: " + want + ")"
}

// ensureConfigLines appends missing `key: value` lines to a memory's ctx.yaml.
// Existing keys are never rewritten — a different value is reported instead.
func ensureConfigLines(path string, pairs [][2]string, write bool) []string {
	cfg, _ := store.ReadManifest(path)
	var out []string
	for _, kv := range pairs {
		// Raw text, not Str: Str is "" for a list, and `skip_dirs: [profil]`
		// would be appended again on every run.
		have := strings.TrimSpace(cfg[kv[0]].Text)
		switch {
		case have == "":
			if write {
				appendLine(path, kv[0]+": "+kv[1])
			}
			out = append(out, "+ ctx.yaml · "+kv[0]+": "+kv[1])
		case have == kv[1]:
			out = append(out, "= ctx.yaml · "+kv[0]+": "+have)
		default:
			out = append(out, "! ctx.yaml · "+kv[0]+": "+have+" (beklenen "+kv[1]+" — dokunulmadi)")
		}
	}
	return out
}

// appendLine adds one line, keeping the file's own line ending and making sure
// the previous last line is terminated.
func appendLine(path, line string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text := string(raw)
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += nl
	}
	return os.WriteFile(path, []byte(text+line+nl), 0o644)
}

// legacyHomeManifest finds the pre-layer fallback: a $HOME/context.yaml whose
// memory_path is this memory.
func legacyHomeManifest(memory string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, store.ManifestName)
	data, err := store.ReadManifest(path)
	if err != nil {
		return ""
	}
	if strings.EqualFold(store.MemoryPathFor(path, data.Str("memory_path")), memory) {
		return path
	}
	return ""
}
