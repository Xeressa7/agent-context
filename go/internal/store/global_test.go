package store

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeHome sets both variables os.UserHomeDir reads ($USERPROFILE on Windows).
func fakeHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

// globalArea builds a personal memory and points CTX_GLOBAL at it.
func globalArea(t *testing.T) string {
	t.Helper()
	mem := filepath.Join(t.TempDir(), "kisisel")
	write(t, filepath.Join(mem, MemoryConfigName), "kind: personal\nproject: kisisel\n")
	t.Setenv("CTX_GLOBAL", mem)
	return mem
}

func TestGlobalContextFromEnvAndConfig(t *testing.T) {
	if _, ok := GlobalContext(); ok {
		t.Fatal("CTX_GLOBAL=off iken genel katman olmamalı")
	}
	mem := globalArea(t)
	g, ok := GlobalContext()
	if !ok || g.MemoryPath != mem || g.Layer != LayerGlobal || !g.Personal || g.ManifestPath != "" {
		t.Fatalf("genel katman = %+v", g)
	}
	if g.Data.Str("project") != "kisisel" {
		t.Errorf("proje adı hafızanın ctx.yaml'ından gelmeli: %q", g.Data.Str("project"))
	}

	// Config yolu: env boşsa XDG config okunur, ~ açılır, ayarlar taşınır.
	home := t.TempDir()
	fakeHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CTX_GLOBAL", "")
	write(t, filepath.Join(home, ".memory", MemoryConfigName), "kind: personal\n")
	write(t, filepath.Join(home, ".config", "agent-context", GlobalConfigName),
		"global_memory: ~/.memory\nindex_budget: 1500\n")
	g, ok = GlobalContext()
	if !ok || g.MemoryPath != filepath.Join(home, ".memory") {
		t.Fatalf("config'teki ~/.memory çözülmeli: %+v %v", g, ok)
	}
	if g.Data.Str("index_budget") != "1500" || g.Data.Str("task_state") != "~/.memory/tasks/OPEN.md" {
		t.Errorf("ayar/gösterim yolu = %q / %q", g.Data.Str("index_budget"), g.Data.Str("task_state"))
	}
}

func TestLoadContextFallsBackToGlobal(t *testing.T) {
	mem := globalArea(t)
	ctx, err := LoadContext(t.TempDir())
	if err != nil || ctx.Layer != LayerGlobal || ctx.MemoryPath != mem {
		t.Fatalf("manifest yoksa birincil katman genel olmalı: %+v %v", ctx, err)
	}

	// Genel hafızayı gösteren eski ~/context.yaml yedeği de genel katmandır.
	root := t.TempDir()
	write(t, filepath.Join(root, ManifestName), "project: x\nmemory_path: "+filepath.ToSlash(mem)+"\n")
	ctx, err = LoadContext(root)
	if err != nil || ctx.Layer != LayerGlobal || ctx.ManifestPath != "" {
		t.Errorf("genel hafızayı gösteren manifest genel katman olmalı: %+v %v", ctx, err)
	}
	if _, err := LoadLayer(root, LayerProject); err == nil {
		t.Error("orada proje katmanı yok")
	}
}

// Genel katman symlink'le gösterilse bile manifestin gerçek hafıza kökü
// korunmalı: aksi halde dönen genel bağlam symlink yolunu taşır ve not
// araması kök symlink'ini izleyemeyen yürüyüşte boş döner.
func TestLoadContextSymlinkGlobalKeepsManifestMemory(t *testing.T) {
	root := t.TempDir()
	mem := filepath.Join(root, "mem")
	write(t, filepath.Join(mem, "domain", "x.md"), "---\ntitle: X\n---\n\ngovde\n")
	link := filepath.Join(root, "memlink")
	if err := os.Symlink(mem, link); err != nil {
		t.Skipf("symlink kurulamadı: %v", err)
	}
	t.Setenv("CTX_GLOBAL", link)

	proj := filepath.Join(root, "proje")
	write(t, filepath.Join(proj, ManifestName), "project: p\nmemory_path: "+filepath.ToSlash(mem)+"\n")

	ctx, err := LoadContext(proj)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Layer != LayerGlobal {
		t.Fatalf("aynı dizini gösteren manifest genel katman dönmeliydi: %+v", ctx)
	}
	if ctx.MemoryPath != mem {
		t.Errorf("MemoryPath = %q, manifestin çözdüğü yol %q olmalı", ctx.MemoryPath, mem)
	}
	notes, err := LoadNotes(ctx.MemoryPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Rel != "domain/x.md" {
		t.Fatalf("LoadNotes(%q) = %+v, tek not beklenirdi", ctx.MemoryPath, notes)
	}
}

func TestLayersProjectPlusGlobal(t *testing.T) {
	mem := globalArea(t)
	root := t.TempDir()
	write(t, filepath.Join(root, ManifestName), "project: p\nmemory_path: ./mem\n")
	if err := os.MkdirAll(filepath.Join(root, "mem"), 0o755); err != nil {
		t.Fatal(err)
	}
	layers := Layers(root)
	if len(layers) != 2 || layers[0].Layer != LayerProject || layers[1].MemoryPath != mem {
		t.Fatalf("proje + genel beklenir: %+v", layers)
	}
	if layers[0].Personal {
		t.Error("proje hafızası kişisel değil")
	}

	write(t, filepath.Join(root, ManifestName), "project: p\nmemory_path: ./mem\nglobal_layer: off\n")
	if got := Layers(root); len(got) != 1 {
		t.Errorf("global_layer: off genel katmanı kapatmalı: %+v", got)
	}

	t.Setenv("CTX_GLOBAL", "off")
	if got := Layers(t.TempDir()); got != nil {
		t.Errorf("ne manifest ne genel katman: %+v", got)
	}
	if _, err := LoadLayer("", LayerGlobal); err != ErrNoGlobal {
		t.Errorf("genel katman istenip yoksa ErrNoGlobal: %v", err)
	}
}

func TestTildeRoundTrip(t *testing.T) {
	home := t.TempDir()
	fakeHome(t, home)
	p := filepath.Join(home, ".memory", "facts")
	if got := TildePath(p); got != "~/.memory/facts" {
		t.Errorf("TildePath = %q", got)
	}
	if got := ExpandHome("~/.memory/facts"); got != p {
		t.Errorf("ExpandHome = %q", got)
	}
	if got := TildePath("/etc/x"); got != "/etc/x" {
		t.Errorf("ev dışı yol aynen kalmalı: %q", got)
	}
}
