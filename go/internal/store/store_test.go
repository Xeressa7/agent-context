package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Xeressa7/agent-context/go/internal/core"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseManifestShapes(t *testing.T) {
	m := ParseManifest(`
project: yapit          # trailing comment
memory_path: ../yapit-memory
scope: [current, server]
role: current
components:
  api: fastapi
  ui: electron
empty:
review_days: 45
`)

	if got := m.Str("project"); got != "yapit" {
		t.Errorf("project = %q, want %q — comment not stripped?", got, "yapit")
	}
	if got := m.List("scope"); len(got) != 2 || got[0] != "current" || got[1] != "server" {
		t.Errorf("scope = %v, want [current server]", got)
	}
	if got := m.Int("review_days", 90); got != 45 {
		t.Errorf("review_days = %d, want 45", got)
	}
	if got := m.Int("missing", 90); got != 90 {
		t.Errorf("missing review_days = %d, want fallback 90", got)
	}
	if nested := m["components"].Fields; nested["api"].Text != "fastapi" || nested["ui"].Text != "electron" {
		t.Errorf("nested block = %v, want api/ui entries", nested)
	}
	if m["empty"].Fields == nil {
		t.Error("a key with no value should parse as an empty block")
	}
}

// A comma-separated scalar and a bracket list have to mean the same thing —
// otherwise "server, worker" is read as ONE tag and scope matching fails
// silently, which is the bug the shared SplitList exists to prevent.
func TestListAcceptsBothShapes(t *testing.T) {
	bracket := ParseManifest("scope: [a, b]").List("scope")
	scalar := ParseManifest("scope: a, b").List("scope")
	if len(bracket) != 2 || len(scalar) != 2 || bracket[0] != scalar[0] || bracket[1] != scalar[1] {
		t.Errorf("bracket %v != scalar %v", bracket, scalar)
	}
}

func TestRepoScopeFallsBackToRole(t *testing.T) {
	if got := RepoScope(ParseManifest("role: legacy")); len(got) != 1 || got[0] != "legacy" {
		t.Errorf("role fallback = %v, want [legacy]", got)
	}
	if got := RepoScope(ParseManifest("scope: [a]\nrole: legacy")); len(got) != 1 || got[0] != "a" {
		t.Errorf("scope should win over role, got %v", got)
	}
	if got := RepoScope(ParseManifest("project: x")); got != nil {
		t.Errorf("no scope and no role should be nil, got %v", got)
	}
}

func TestFindManifestWalksUp(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ManifestName), "memory_path: ./mem\n")
	deep := filepath.Join(root, "src", "pkg")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}

	found := FindManifest(deep)
	if found == "" {
		t.Fatal("manifest not found from a nested directory")
	}
	if filepath.Base(found) != ManifestName {
		t.Errorf("found %q", found)
	}

	ctx, err := LoadContext(deep)
	if err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	want, _ := filepath.Abs(filepath.Join(root, "mem"))
	if ctx.MemoryPath != want {
		t.Errorf("MemoryPath = %q, want %q (must resolve against the MANIFEST, not the cwd)",
			ctx.MemoryPath, want)
	}
}

func TestLoadContextErrors(t *testing.T) {
	if _, err := LoadContext(t.TempDir()); err == nil {
		t.Error("a directory with no manifest should be an error")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, ManifestName), "project: x\n")
	if _, err := LoadContext(root); err == nil {
		t.Error("a manifest without memory_path should be an error")
	}
}

// Symlink ve hedefi aynı dizindir; harf farkı ise Linux'ta iki ayrı dizindir.
func TestSamePath(t *testing.T) {
	root := t.TempDir()
	gercek := filepath.Join(root, "hafiza")
	if err := os.MkdirAll(gercek, 0o755); err != nil {
		t.Fatal(err)
	}
	if !samePath(gercek, gercek) {
		t.Error("aynı yol kendisiyle eşit olmalı")
	}

	link := filepath.Join(root, "baglanti")
	if err := os.Symlink(gercek, link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	if !samePath(gercek, link) {
		t.Error("symlink hedefiyle aynı dizini göstermeli")
	}

	// Linux'ta yalnız harf farkı olan iki mevcut dizin farklıdır.
	ust := filepath.Join(root, "Mem")
	alt := filepath.Join(root, "mem")
	if err := os.MkdirAll(filepath.Join(ust, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(alt, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	fu, _ := os.Stat(ust)
	fa, _ := os.Stat(alt)
	if os.SameFile(fu, fa) {
		t.Skip("dosya sistemi harf duyarsız; Linux dalı burada ölçülemez")
	}
	if samePath(ust, alt) {
		t.Error("Linux'ta harf farkı olan iki ayrı dizin eşit sayılmamalı")
	}
	if samePath(ust, filepath.Join(root, "MeM")) {
		t.Error("var olmayan harf farklı yol da eşit olmamalı (Linux)")
	}

	// Windows dalı: yollar yokken temizlenmiş abs yollar harf duyarsız kıyaslanır.
	yokA := filepath.Join(root, "YokA")
	yokB := filepath.Join(root, "yoka")
	if samePathFold(yokA, yokB, false) {
		t.Error("Linux kuralında temelsiz yollar birebir kıyaslanmalı")
	}
	if !samePathFold(yokA, yokB, true) {
		t.Error("Windows kuralında temelsiz yollar harf duyarsız kıyaslanmalı")
	}
}

func TestWalkNotesSkipsAndSorts(t *testing.T) {
	mem := t.TempDir()
	write(t, filepath.Join(mem, "README.md"), "scaffolding")
	write(t, filepath.Join(mem, "ctx.yaml"), "skip_dirs: [gecis]\n")
	write(t, filepath.Join(mem, "tasks", "OPEN.md"), "state")
	write(t, filepath.Join(mem, "sessions", "CURRENT.md"), "state")
	write(t, filepath.Join(mem, "gecis", "eski.md"), "project-specific skip")
	write(t, filepath.Join(mem, "domain", "b.md"), "note")
	write(t, filepath.Join(mem, "domain", "a.md"), "note")
	write(t, filepath.Join(mem, "pitfalls", "deep", "c.md"), "note")

	notes, err := WalkNotes(mem)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(notes))
	for i, n := range notes {
		got[i] = n.Rel
	}
	want := []string{"domain/a.md", "domain/b.md", "pitfalls/deep/c.md"}
	if len(got) != len(want) {
		t.Fatalf("walked %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("walked %v, want %v", got, want)
		}
	}
}

// Kök dışını gösteren .md symlink'i not olarak listelenip okunmamalı; kök
// dışındaki dosya hafızaya ait değildir. Gerçek not ve gerçek alt dizin kalır.
func TestWalkNotesSkipsSymlinks(t *testing.T) {
	mem := t.TempDir()
	dis := t.TempDir()
	outsideFile := filepath.Join(dis, "gizli.md")
	write(t, outsideFile, "kök dışı not")
	write(t, filepath.Join(dis, "kutu", "x.md"), "dizin içi")
	write(t, filepath.Join(mem, "domain", "gercek.md"), "gerçek not")
	write(t, filepath.Join(mem, "alt", "c.md"), "alt not")

	if err := os.Symlink(outsideFile, filepath.Join(mem, "domain", "sizan.md")); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	if err := os.Symlink(filepath.Join(dis, "kutu"), filepath.Join(mem, "sizandir")); err != nil {
		t.Skipf("dizin symlink'i kurulamadı: %v", err)
	}

	notes, err := WalkNotes(mem)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(notes))
	for i, n := range notes {
		got[i] = n.Rel
	}
	want := []string{"alt/c.md", "domain/gercek.md"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("WalkNotes = %v, want %v (symlink'li girdiler atlanmalı)", got, want)
	}

	loaded, err := LoadNotes(mem)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 {
		t.Fatalf("LoadNotes %d not döndü, symlink'ler okunmamalı: %+v", len(loaded), loaded)
	}
	for _, n := range loaded {
		if n.Rel == "domain/sizan.md" || filepath.Base(filepath.Dir(n.Abs)) == "sizandir" {
			t.Errorf("symlink notu yüklendi: %s", n.Rel)
		}
	}
}

// Kökün kendisi bir symlink olduğunda bile hafıza taranabilmeli: genel katman
// symlink yoluyla yapılandırılmış olabilir. Göreli yollar aynı ağaçtan gelir.
func TestWalkNotesSymlinkRoot(t *testing.T) {
	real := t.TempDir()
	write(t, filepath.Join(real, "domain", "n.md"), "---\ntitle: N\n---\n\ngovde\n")
	link := filepath.Join(t.TempDir(), "hafizalink")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}

	notes, err := WalkNotes(link)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Rel != "domain/n.md" {
		t.Fatalf("WalkNotes(symlink kök) = %+v, domain/n.md beklenirdi", notes)
	}
	loaded, err := LoadNotes(link)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].Rel != "domain/n.md" {
		t.Fatalf("LoadNotes(symlink kök) = %+v, tek not beklenirdi", loaded)
	}
}

// Symlink olmayan normal kökte davranış değişmemeli.
func TestWalkNotesPlainRootUnchanged(t *testing.T) {
	mem := t.TempDir()
	write(t, filepath.Join(mem, "domain", "a.md"), "---\ntitle: A\n---\n\ngovde\n")
	notes, err := WalkNotes(mem)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Rel != "domain/a.md" {
		t.Fatalf("WalkNotes(normal kök) = %+v", notes)
	}
	if notes[0].Abs != filepath.Join(mem, "domain", "a.md") {
		t.Errorf("Abs = %q, beklenen %q", notes[0].Abs, filepath.Join(mem, "domain", "a.md"))
	}
}

// Kırık kök symlink sessizce boş hafıza döndürmemeli; hata çağırana gitmeli.
func TestWalkNotesBrokenSymlinkRootErrors(t *testing.T) {
	link := filepath.Join(t.TempDir(), "kirik")
	if err := os.Symlink(filepath.Join(t.TempDir(), "olmayan"), link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	if notes, err := WalkNotes(link); err == nil {
		t.Errorf("WalkNotes(kırık symlink kök) hata dönmeli, döndü: %+v", notes)
	}
	if notes, err := LoadNotes(link); err == nil {
		t.Errorf("LoadNotes(kırık symlink kök) hata dönmeli, döndü: %+v", notes)
	}
}

// Symlink döngüsü de hata olmalı, sessiz boş sonuç değil.
func TestWalkNotesSymlinkLoopRootErrors(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	if notes, err := WalkNotes(a); err == nil {
		t.Errorf("WalkNotes(döngü symlink kök) hata dönmeli, döndü: %+v", notes)
	}
	if notes, err := LoadNotes(a); err == nil {
		t.Errorf("LoadNotes(döngü symlink kök) hata dönmeli, döndü: %+v", notes)
	}
}

// Manifest köşeli listesindeki tırnaklı öğe tek etiket olmalı; not tarafıyla
// aynı biçim. Aksi halde scope eşleşmesi sessizce düşer.
func TestParseManifestQuotedListItem(t *testing.T) {
	m := ParseManifest("scope: ['alpha, beta']\n")
	got := m.List("scope")
	if len(got) != 1 || got[0] != "alpha, beta" {
		t.Fatalf("List(scope) = %v, want [alpha, beta]", got)
	}
	items := m["scope"].Items
	if len(items) != 1 || items[0] != "alpha, beta" {
		t.Fatalf("Items = %v, want [alpha, beta]", items)
	}
	// Basit, boşluklu, yorumlu ve boş liste davranışı aynı kalmalı.
	if got := ParseManifest("scope: [a, b]\n").List("scope"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("simple list = %v, want [a b]", got)
	}
	if got := ParseManifest("scope: [ 'a' , b ] # yorum\n").List("scope"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("spaced/commented list = %v, want [a b]", got)
	}
	if got := ParseManifest("scope: []\n").List("scope"); len(got) != 0 {
		t.Errorf("empty list = %v, want empty", got)
	}
}

// Uçtan uca: not front matter'ındaki tırnaklı scope ile manifestteki aynı
// değer core.Visible eşleşmeli.
func TestQuotedScopeMatchesManifestScope(t *testing.T) {
	note := core.ParseFrontMatter("---\nscope: ['alpha, beta']\n---\n\ngovde\n")
	manifest := ParseManifest("scope: ['alpha, beta']\n")
	if !core.Visible(note, RepoScope(manifest), false) {
		t.Fatalf("note scope %q manifest scope %v ile eşleşmedi",
			note["scope"], RepoScope(manifest))
	}
}

func TestLoadNotesSplitsHeaderAndBody(t *testing.T) {
	mem := t.TempDir()
	write(t, filepath.Join(mem, "domain", "x.md"),
		"---\ntitle: Baslik\nscope: [current]\n---\n\ngovde metni\n")

	notes, err := LoadNotes(mem)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 {
		t.Fatalf("got %d notes", len(notes))
	}
	n := notes[0]
	if n.FrontMatter["title"] != "Baslik" {
		t.Errorf("title = %q", n.FrontMatter["title"])
	}
	if n.FrontMatter["scope"] != "current" {
		t.Errorf("scope = %q, want the flattened %q", n.FrontMatter["scope"], "current")
	}
	if n.Body != "\ngovde metni\n" {
		t.Errorf("body = %q — front matter must not leak into the body", n.Body)
	}
}
