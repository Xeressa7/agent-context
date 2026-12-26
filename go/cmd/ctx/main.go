// Command ctx is the agent context tool.
//
// Behavior is locked by the golden vectors in tests/vectors plus the Go test
// suite; the vectors are the language-independent contract.
package main

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/cli"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

const usage = `ctx — agent context araci (Go)

Kullanim:
  ctx search <sorgu> [--repo YOL] [--layer proje|genel] [--all] [--top N] [--min PUAN] [--history]
  ctx index [--repo YOL] [--layer proje|genel] [--all] [--write] [--check]
  ctx validate [--repo YOL] [--layer proje|genel] [--memory YOL] [--full]
  ctx doctor [--repo YOL]
  ctx close [--repo YOL] [--layer proje|genel] [--none [GEREKCE]] [--note YOL]... [--check]
  ctx init <proje> [--memory-path YOL] [--role current|legacy] [--components LISTE]
  ctx migrate [--repo YOL] [--dry-run]
  ctx bootstrap --project AD [--memory-path YOL] [--role ...] [--components ...] [--dry-run] [--update-skills]
  ctx bootstrap --global [--memory-path ~/.memory] [--project kisisel] [--dry-run]   (her yerde gorunen kisisel katman)
  ctx hook index | capture-check | recall | flush | prompt  (oturum kancalari — harness cagirir)
   ctx preferences [--repo YOL] [--profile normal|ekonomik|manuel] [--index-budget N]
  ctx audit [--repo YOL] [--top N]       (Geçerli/Tarihçe düzenine geçmesi gereken notlar — salt okunur)
  ctx stale [--repo YOL] [--all | --since TARIH] [--top N]  [--weak] [--no-lost] (anlattığı kod nottan sonra değişen + andığı ad kodda kalmayan notlar — salt okunur)
  ctx install                 (bu binary'yi canli kurulum yap; sonrasi kendini gunceller)
  ctx self-update [--check]   (canli kurulumu simdi guncelle; --check yalniz bakar)
  ctx version [--json]
  ctx recap [--repo YOL]      (devam sorusu: proje durumu + kisisel kimlik paketi)
  ctx sync                    (ortak hafizayi diger bilgisayarlarla esitle; normalde arka planda kendisi kosar)
  ctx project [--name AD]     (bu git projesine ortak hafizada klasor ac)
  ctx project add-remote ADRES... | remove ID | adopt DIZIN --backup DIZIN [--apply|--undo]
  ctx schedule install|remove [--dry-run]  (iki dakikada bir arka plan esitlemesi)
  ctx rule "kural — gerekce"  (kisisel kurala ekle; ~/.claude/CLAUDE.md importuyla her oturumda)

Butun komutlar Go'da. Eski Turkce bayrak adlari gizli takma ad olarak kabul edilir.
`

func main() {
	os.Exit(run(cli.Env{Out: os.Stdout, Err: os.Stderr, In: os.Stdin}, os.Args[1:]))
}

// run dispatches argv. Env is injected (not read from the process) so tests
// can run the whole command line with buffers — including the flag parsing
// that used to be covered only by the cross-implementation comparison.
func run(env cli.Env, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}

	switch args[0] {
	case "sync", "tick", "version", "install", "self-update", "schedule", "help", "-h", "--help":
	default:
		cli.RepairShared()
	}
	switch args[0] {
	case "search":
		return runSearch(env, args[1:])
	case "index":
		return runIndex(env, args[1:])
	case "validate":
		return runValidate(env, args[1:])
	case "doctor":
		return runDoctor(env, args[1:])
	case "close":
		return runClose(env, args[1:])
	case "init":
		return runInit(env, args[1:])
	case "migrate":
		return runMigrate(env, args[1:])
	case "bootstrap":
		return runBootstrap(env, args[1:])
	case "hook":
		return runHook(env, args[1:])
	case "preferences":
		return runPreferences(env, args[1:])
	case "audit":
		return runMaintenance(env, args[1:])
	case "stale":
		return runStale(env, args[1:])
	case "self-update":
		return runSelfUpdate(env, args[1:])
	case "sync":
		fs := newFlagSet("sync")
		opts := cli.SyncOptions{}
		fs.BoolVar(&opts.Quiet, "quiet", false, "hicbir sey yazma (kancalar)")
		fs.DurationVar(&opts.Delay, "delay", 0, "baslamadan once bekle")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return cli.Sync(env, opts)
	case "tick": // run by the OS scheduler
		return cli.Tick()
	case "project":
		fs := newFlagSet("project")
		opts := cli.ProjectOptions{}
		fs.StringVar(&opts.Repo, "repo", "", "projenin dizini")
		fs.StringVar(&opts.Name, "name", "", "gorunen ad (varsayilan: depo adi)")
		adopt := cli.AdoptOptions{}
		fs.StringVar(&adopt.Backup, "backup", "", "[adopt] eski klasorun tasinacagi dizin")
		fs.BoolVar(&adopt.Apply, "apply", false, "[adopt] tasi ve bagla (yoksa yalniz denetler)")
		fs.BoolVar(&adopt.Undo, "undo", false, "[adopt] geri al")
		flags, rest := reorder(fs, args[1:])
		if err := fs.Parse(flags); err != nil {
			return 2
		}
		switch {
		case len(rest) > 1 && rest[0] == "add-remote":
			return cli.ProjectAddRemote(env, opts, rest[1:])
		case len(rest) == 2 && rest[0] == "remove":
			return cli.ProjectRemove(env, rest[1])
		case len(rest) == 2 && rest[0] == "adopt":
			adopt.Project = rest[1]
			return cli.ProjectAdopt(env, adopt)
		}
		if len(rest) > 0 {
			fmt.Fprintln(os.Stderr, "Kullanim: ctx project [--name AD] | add-remote <adres>... | remove <id> | adopt <proje-dizini> --backup <dizin> [--apply | --undo]")
			return 2
		}
		return cli.ProjectCreate(env, opts)
	case "scan-history": // used by scripts/import_memory.py
		fs := newFlagSet("scan-history")
		opts := cli.ScanOptions{}
		fs.StringVar(&opts.Memory, "memory", "", "taranacak hafiza deposu")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return cli.ScanHistory(env, opts)
	case "schedule":
		fs := newFlagSet("schedule")
		opts := cli.ScheduleOptions{}
		fs.BoolVar(&opts.Dry, "dry-run", false, "hicbir sey yazma, ne yapacagini goster")
		flags, rest := reorder(fs, args[1:])
		if err := fs.Parse(flags); err != nil {
			return 2
		}
		if len(rest) == 1 {
			opts.Action = rest[0]
		}
		return cli.Schedule(env, opts)
	case "install":
		if err := newFlagSet("install").Parse(args[1:]); err != nil {
			return 2
		}
		return cli.Install(env)
	case "version":
		fs := newFlagSet("version")
		asJSON := fs.Bool("json", false, "makine okur bicim")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return cli.Version(env, *asJSON)
	case "rule":
		out, errOut := env.Out, env.Err
		if out == nil {
			out = os.Stdout
		}
		if errOut == nil {
			errOut = os.Stderr
		}
		if len(args) > 1 && (args[1] == "-h" || args[1] == "--help") {
			fmt.Fprintln(out, `Kullanim: ctx rule "kural — gerekce"`)
			return 0
		}
		rest := args[1:]
		var text []string
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "--" {
				text = append(text, rest[i+1:]...)
				break
			}
			// Yalniz `-A` / `--A` bicimi bayrak sayilir; `- önce...` metindir.
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				dashes := 1
				if strings.HasPrefix(arg, "--") {
					dashes = 2
				}
				if dashes < len(arg) {
					c := arg[dashes]
					if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
						fmt.Fprintf(errOut, "HATA: bilinmeyen secenek: %s\n", arg)
						return 2
					}
				}
			}
			text = append(text, arg)
		}
		if len(text) == 0 {
			fmt.Fprint(errOut, "HATA: kural metni verilmedi: ctx rule \"kural — gerekce\"\n")
			return 2
		}
		return cli.Rule(env, cli.RuleOptions{Text: strings.Join(text, " ")})
	case "recap":
		fs := newFlagSet("recap")
		opts := cli.RecapOptions{}
		fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return cli.Recap(env, opts)
	case "-h", "--help", "help":
		fmt.Fprint(os.Stdout, usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "HATA: bilinmeyen komut: %s\n\n%s", args[0], usage)
		return 2
	}
}

// reorder moves positional arguments behind the flags.
//
// Go's flag package STOPS at the first non-flag token, so `search hakedis
// --top 3` would silently drop --top. Python's argparse accepts either order,
// and the two are compared verbatim — a flag that works in one and is ignored
// in the other is worse than a crash, because nothing says anything went wrong.
//
// Whether a flag consumes the next token is asked of the FlagSet itself rather
// than kept in a second list that would drift out of date.
func reorder(fs *flag.FlagSet, args []string) (flags, positional []string) {
	takesValue := func(name string) bool {
		f := fs.Lookup(strings.TrimLeft(name, "-"))
		if f == nil {
			return false // unknown: let flag.Parse produce the error
		}
		boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool })
		return !(ok && boolFlag.IsBoolFlag())
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(arg) > 1 && arg[0] == '-' {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") && takesValue(arg) && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, arg)
	}
	return flags, positional
}

func runSearch(env cli.Env, args []string) int {
	fs := newFlagSet("search")
	opts := cli.SearchOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.BoolVar(&opts.All, "all", false, "kapsam filtresi uygulama")
	fs.IntVar(&opts.Top, "top", 8, "en fazla kac kanonik sonuc gosterilsin")
	fs.Float64Var(&opts.Min, "min", 0, "bu puanin altindaki sonuclari gizle")
	boolFlag(fs, &opts.History, "history", "tarihce", "notlarin Tarihce bolumlerinde de ara")
	fs.StringVar(&opts.Layer, "layer", "", "yalniz bir katman: proje | genel")
	flags, rest := reorder(fs, args)
	if err := fs.Parse(flags); err != nil {
		return 2
	}
	if len(rest) == 0 {
		fmt.Fprint(os.Stderr, "HATA: sorgu verilmedi.\n")
		return 2
	}
	opts.Query = strings.Join(rest, " ")
	return cli.Search(env, opts)
}

func runIndex(env cli.Env, args []string) int {
	fs := newFlagSet("index")
	opts := cli.IndexOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.BoolVar(&opts.All, "all", false, "kapsam filtresi uygulama")
	boolFlag(fs, &opts.Write, "write", "yaz", "hedef dosyalardaki ctx:index blogunu tazele")
	boolFlag(fs, &opts.Check, "check", "kontrol", "bloklar bayat mi? yazmaz; bayatsa cikis 1")
	fs.StringVar(&opts.Layer, "layer", "", "katman: proje | genel")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Index(env, opts)
}

func runValidate(env cli.Env, args []string) int {
	fs := newFlagSet("validate")
	opts := cli.ValidateOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.StringVar(&opts.Memory, "memory", "", "hafiza deposunun yolu (manifest aramayi atlar)")
	fs.StringVar(&opts.Layer, "layer", "", "katman: proje | genel")
	boolFlag(fs, &opts.Full, "full", "tam", "PII/secret taramasini da kos (pahali)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Validate(env, opts)
}

func runDoctor(env cli.Env, args []string) int {
	fs := newFlagSet("doctor")
	var repo string
	fs.StringVar(&repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Doctor(env, repo)
}

// runClose parses by hand rather than with flag: `--none` takes an OPTIONAL
// argument (argparse's nargs="?"), which the flag package cannot express, and
// `--note` is repeatable. The Turkish spellings stay as hidden aliases.
func runClose(env cli.Env, args []string) int {
	opts := cli.CloseOptions{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, inline, hasInline := strings.Cut(arg, "=")
		next := func() (string, bool) {
			if hasInline {
				return inline, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		switch name {
		case "--repo", "-repo":
			v, ok := next()
			if !ok {
				fmt.Fprintf(os.Stderr, "HATA: --repo bir deger bekliyor.\n")
				return 2
			}
			opts.Repo = v
		case "--note", "-note", "--not", "-not":
			v, ok := next()
			if !ok {
				fmt.Fprintf(os.Stderr, "HATA: --note bir yol bekliyor.\n")
				return 2
			}
			opts.Notes = append(opts.Notes, v)
		case "--check", "-check", "--kontrol", "-kontrol":
			opts.Check = true
		case "--layer", "-layer", "--katman", "-katman":
			v, ok := next()
			if !ok {
				fmt.Fprintf(os.Stderr, "HATA: --layer bir deger bekliyor (proje | genel).\n")
				return 2
			}
			opts.Layer = v
		case "--none", "-none", "--yok", "-yok":
			opts.None = true
			if hasInline {
				opts.NoneReason = inline
			} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				opts.NoneReason = args[i]
			}
		case "-h", "--help":
			fmt.Fprintln(os.Stdout, "Kullanim: ctx close [--repo YOL] [--layer proje|genel] [--none [GEREKCE]] [--note YOL]... [--check]")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "HATA: bilinmeyen secenek: %s\n", arg)
			return 2
		}
	}
	return cli.Close(env, opts)
}

func runInit(env cli.Env, args []string) int {
	fs := newFlagSet("init")
	opts := cli.InitOptions{}
	fs.StringVar(&opts.MemoryPath, "memory-path", "", "hafiza deposunun yolu")
	fs.StringVar(&opts.Role, "role", "current", "kapsam etiketi (current|legacy)")
	fs.StringVar(&opts.Components, "components", "app", "bilesen listesi")
	flags, rest := reorder(fs, args)
	if err := fs.Parse(flags); err != nil {
		return 2
	}
	if len(rest) == 0 {
		fmt.Fprint(os.Stderr, "HATA: proje adi verilmedi.\n")
		return 2
	}
	opts.Project = rest[0]
	return cli.Init(env, opts)
}

func runMigrate(env cli.Env, args []string) int {
	fs := newFlagSet("migrate")
	opts := cli.MigrateOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	boolFlag(fs, &opts.Dry, "dry-run", "kuru", "hicbir sey yazma, ne yapacagini goster")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Migrate(env, opts)
}

func runBootstrap(env cli.Env, args []string) int {
	fs := newFlagSet("bootstrap")
	opts := cli.BootstrapOptions{}
	global := false
	fs.BoolVar(&global, "global", false, "genel (kisisel) katmani kur: ~/.memory + kullanici ayari; cwd'ye yazmaz")
	stringFlag(fs, &opts.Project, "project", "proje", "proje adi (zorunlu; --global ile varsayilan kisisel)")
	fs.BoolVar(&opts.UpdateSkills, "update-skills", false, "sablondan farkli skill dosyalarini sablonla degistir")
	fs.StringVar(&opts.MemoryPath, "memory-path", "", "hafiza deposunun yolu")
	fs.StringVar(&opts.Role, "role", "current", "kapsam etiketi (current|legacy)")
	fs.StringVar(&opts.Components, "components", "", "bilesen listesi")
	boolFlag(fs, &opts.Dry, "dry-run", "kuru", "hicbir sey yazma, ne yapacagini goster")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if global {
		return cli.BootstrapGlobal(env, cli.GlobalBootstrapOptions{
			Memory: opts.MemoryPath, Project: opts.Project, Dry: opts.Dry})
	}
	if opts.Project == "" {
		fmt.Fprint(os.Stderr, "HATA: --project zorunlu.\n")
		return 2
	}
	return cli.Bootstrap(env, opts)
}

// runPreferences scans the raw args for --index-budget the way argparse sees
// "given": a passed-but-invalid value (0, negative) must reach the command
// and fail there, not look like "not passed".
func runPreferences(env cli.Env, args []string) int {
	fs := newFlagSet("preferences")
	opts := cli.PreferencesOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.StringVar(&opts.Profile, "profile", "", "hazir profil (normal|ekonomik|manuel)")
	fs.IntVar(&opts.Budget, "index-budget", 0, "harita butcesi, karakter")
	for _, a := range args {
		name := a
		if i := strings.Index(a, "="); i >= 0 {
			name = a[:i]
		}
		if name == "-index-budget" || name == "--index-budget" {
			opts.BudgetGiven = true
			break
		}
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Preferences(env, opts)
}

func runMaintenance(env cli.Env, args []string) int {
	fs := newFlagSet("audit")
	opts := cli.MaintenanceOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.IntVar(&opts.Top, "top", 20, "en fazla kac aday gosterilsin (0 = hepsi)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Maintenance(env, opts)
}

func runStale(env cli.Env, args []string) int {
	fs := newFlagSet("stale")
	opts := cli.StaleOptions{}
	fs.StringVar(&opts.Repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.BoolVar(&opts.All, "all", false, "yalniz bu oturum degil, her notun kendi tarihinden beri")
	fs.StringVar(&opts.Since, "since", "", "pencere baslangici: YYYY-MM-DD ya da YYYY-MM-DDTHH:MM")
	fs.IntVar(&opts.Top, "top", 0, "en fazla kac not gosterilsin (0 = hepsi)")
	fs.BoolVar(&opts.Weak, "weak", false, "notun andigi sembole dokunmayan degisiklikleri de goster")
	fs.BoolVar(&opts.NoLost, "no-lost", false, "kayip sembol bolumunu (katman 2) atla")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.Stale(env, opts)
}

func runSelfUpdate(env cli.Env, args []string) int {
	fs := newFlagSet("self-update")
	opts := cli.SelfUpdateOptions{}
	fs.BoolVar(&opts.Check, "check", false, "yalniz bak, hicbir sey yazma")
	fs.BoolVar(&opts.Background, "background", false, "sessiz ve seyrek: vakti gelmediyse hicbir sey yapma")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return cli.SelfUpdate(env, opts)
}

// updateTrigger picks the hooks that run once per session: its start and end.
func updateTrigger(args []string) bool {
	for _, a := range args {
		if strings.HasSuffix(a, "precompact") {
			return false
		}
	}
	return slices.Contains(args, "index") || slices.Contains(args, "flush")
}

// maybeUpdate is a variable so tests can see when it is called.
var maybeUpdate = update.MaybeDetached

// runHook dispatches the SessionStart hooks. They live in the binary rather
// than in copied script files so that a working install needs nothing but ctx.
func runHook(env cli.Env, args []string) int {
	// First of all, even before the flags: a build whose hooks are broken still
	// has to be able to replace itself.
	if updateTrigger(args) {
		maybeUpdate()
	}
	fs := newFlagSet("hook")
	var repo, transcript, tool, reason string
	fs.StringVar(&repo, "repo", "", "manifest aramasinin baslayacagi dizin")
	fs.StringVar(&transcript, "transcript", "", "[flush] okunacak oturum dokumu (JSONL)")
	stringFlag(fs, &tool, "tool", "arac", "[flush] claude | codex | hermes")
	stringFlag(fs, &reason, "reason", "sebep", "[flush] sessionend | precompact")
	flags, rest := reorder(fs, args)
	if err := fs.Parse(flags); err != nil {
		return 2
	}
	if len(rest) == 0 {
		fmt.Fprint(os.Stderr, "HATA: hook adi verilmedi (index | capture-check | recall | flush | prompt).\n")
		return 2
	}
	switch rest[0] {
	case "index":
		return cli.HookIndex(env, repo)
	case "capture-check":
		return cli.HookCaptureCheck(env, repo)
	case "recall":
		return cli.HookRecall(env, repo)
	case "prompt":
		return cli.HookPrompt(env, repo)
	case "flush":
		return cli.HookFlush(env, cli.FlushOptions{
			Repo: repo, Transcript: transcript, Tool: tool, Reason: reason})
	default:
		fmt.Fprintf(os.Stderr, "HATA: bilinmeyen hook: %s\n", rest[0])
		return 2
	}
}

// legacyFlags are the Turkish flag names from before the English rename. They
// keep working (hooks registered in users' settings.json and docs in other
// repos call them) but stay out of the usage text.
var legacyFlags = map[string]bool{
	"yaz": true, "kuru": true, "kontrol": true, "tam": true, "tarihce": true,
	"proje": true, "arac": true, "sebep": true,
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Kullanim: ctx %s:\n", name)
		fs.VisitAll(func(f *flag.Flag) {
			if !legacyFlags[f.Name] {
				fmt.Fprintf(fs.Output(), "  --%s\n    \t%s\n", f.Name, f.Usage)
			}
		})
	}
	return fs
}

// boolFlag/stringFlag register the English name and its Turkish alias on the
// SAME variable, so both spellings are indistinguishable after parsing.
func boolFlag(fs *flag.FlagSet, p *bool, name, legacy, usage string) {
	fs.BoolVar(p, name, false, usage)
	fs.BoolVar(p, legacy, false, usage+" (eski ad)")
}

func stringFlag(fs *flag.FlagSet, p *string, name, legacy, usage string) {
	fs.StringVar(p, name, "", usage)
	fs.StringVar(p, legacy, "", usage+" (eski ad)")
}
