package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Layer names. A session sees at most two: the PROJECT memory found by walking
// up from the working directory, and one GLOBAL (personal) memory that follows
// the user everywhere — who they are, their machine, their preferences.
//
// Why two and not "walk up to ~/context.yaml": the walk returns ONE manifest,
// so a personal memory placed at $HOME is a fallback, never a layer — inside a
// project it is invisible (measured 2026-11-25: `ctx search sudo` in yapit
// returned only yapit notes) and every repo under $HOME without its own
// manifest silently dumps its digests into it. See SPEC "Genel katman".
const (
	LayerProject = "proje"
	LayerGlobal  = "genel"
)

// GlobalConfigName is the user-level settings file under the XDG config dir.
const GlobalConfigName = "config.yaml"

// globalEnv overrides the config: "off" disables the global layer, any other
// value is the memory path. Tests and CI set it so a developer's real personal
// memory never leaks into a run.
const globalEnv = "CTX_GLOBAL"

// GlobalConfigPath is ${XDG_CONFIG_HOME:-~/.config}/agent-context/config.yaml.
func GlobalConfigPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "agent-context", GlobalConfigName)
}

// ExpandHome turns a leading "~" into the home directory. Config files are
// written by hand and `~/.memory` is how people write it.
func ExpandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[1:])
}

// TildePath is the inverse, for display: paths under $HOME are shown as ~/...,
// which is both shorter in an injected map and the same on every machine.
func TildePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.ToSlash(p)
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(p)
	}
	return "~/" + filepath.ToSlash(rel)
}

// IsPersonal reports `kind: personal` in a memory's own ctx.yaml. That is a
// property of the MEMORY (like consumers): a personal memory has no code to go
// stale against, no consumers and no scope.
func IsPersonal(memory string) bool {
	return strings.EqualFold(strings.TrimSpace(MemoryConfig(memory).Str("kind")), "personal")
}

func globalOff(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "0", "false", "no", "kapali", "kapalı", "yok":
		return true
	}
	return false
}

// GlobalMemory is the global layer's memory directory, or "" when there is
// none (no config, layer switched off, or the directory is missing).
func GlobalMemory() string {
	raw, fromEnv := os.LookupEnv(globalEnv)
	if fromEnv && globalOff(raw) {
		return ""
	}
	if !fromEnv || strings.TrimSpace(raw) == "" {
		cfg, err := ReadManifest(GlobalConfigPath())
		if err != nil {
			return ""
		}
		raw = cfg.Str("global_memory")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mem, err := filepath.Abs(ExpandHome(filepath.FromSlash(raw)))
	if err != nil {
		return ""
	}
	if info, err := os.Stat(mem); err != nil || !info.IsDir() {
		return ""
	}
	return mem
}

// GlobalContext returns the global layer as a Context. It has no manifest: its
// settings (index_budget, index_style, auto_index, auto_recall) come from the
// user config, and the display paths are spelled from $HOME so the agent can
// open them from any working directory.
func GlobalContext() (Context, bool) {
	mem := GlobalMemory()
	if mem == "" {
		return Context{}, false
	}
	data := Manifest{}
	if cfg, err := ReadManifest(GlobalConfigPath()); err == nil {
		for _, key := range []string{"index_budget", "index_style", "auto_index", "auto_recall"} {
			if v, ok := cfg[key]; ok {
				data[key] = v
			}
		}
	}
	project := MemoryConfig(mem).Str("project")
	if project == "" {
		project = LayerGlobal
	}
	shown := TildePath(mem)
	data["project"] = Value{Text: project}
	data["memory_path"] = Value{Text: mem}
	data["task_state"] = Value{Text: shown + "/tasks/OPEN.md"}
	data["session_state"] = Value{Text: shown + "/sessions/CURRENT.md"}
	return Context{Data: data, MemoryPath: mem, Layer: LayerGlobal, Personal: true}, true
}

// ErrNoGlobal is returned when the global layer is asked for but not set up.
var ErrNoGlobal = errors.New("genel katman tanimli degil (`ctx bootstrap --global`)")

// LoadLayer resolves one named layer: "" is the primary (see LoadContext),
// "genel"/"global" the global layer, "proje"/"project" the project manifest only.
func LoadLayer(start, layer string) (Context, error) {
	switch strings.ToLower(strings.TrimSpace(layer)) {
	case "":
		return LoadContext(start)
	case LayerGlobal, "global", "kisisel", "kişisel":
		if g, ok := GlobalContext(); ok {
			return g, nil
		}
		return Context{}, ErrNoGlobal
	case LayerProject, "project":
		ctx, err := loadProject(start)
		if err != nil {
			return Context{}, err
		}
		if ctx.Layer == LayerGlobal {
			return Context{}, errors.New("bu dizinin proje hafizasi yok (en yakin manifest genel katmani gosteriyor)")
		}
		return ctx, nil
	}
	return Context{}, errors.New("bilinmeyen katman: " + layer + " (proje | genel)")
}

// Layers is every layer a session in start sees, primary first: the project
// memory (if any) and then the global one — unless the project opts out with
// `global_layer: off`, or both are the same memory.
func Layers(start string) []Context {
	primary, err := LoadContext(start)
	if err != nil {
		return nil
	}
	out := []Context{primary}
	if primary.Layer != LayerProject || globalOff(primary.Data.Str("global_layer")) {
		return out
	}
	if g, ok := GlobalContext(); ok && !strings.EqualFold(g.MemoryPath, primary.MemoryPath) {
		out = append(out, g)
	}
	return out
}
