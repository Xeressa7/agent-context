package store

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

// projectSettings are the manifest keys a project without a context.yaml may
// carry in its project.yaml.
var projectSettings = []string{"scope", "components", "index_budget", "index_style",
	"index_components", "auto_index", "auto_recall", "global_layer"}

// brainContext builds the context of a project that lives in the shared memory
// and has no manifest: nothing is written into the project for it.
func brainContext(p brain.Project) Context {
	data := Manifest{}
	if cfg, err := ReadManifest(filepath.Join(p.Dir, brain.ProjectFile)); err == nil {
		for _, key := range projectSettings {
			if v, ok := cfg[key]; ok {
				data[key] = v
			}
		}
	}
	shown := TildePath(p.Dir)
	data["project"] = Value{Text: p.Name}
	data["memory_path"] = Value{Text: p.Dir}
	data["task_state"] = Value{Text: shown + "/tasks/OPEN.md"}
	data["session_state"] = Value{Text: shown + "/sessions/CURRENT.md"}
	return Context{Data: data, MemoryPath: p.Dir, Layer: LayerProject, Root: p.Root}
}

// ProjectByID opens a project memory by its folder name.
func ProjectByID(id string) (Context, bool) {
	mem := GlobalMemory()
	if mem == "" || id == "" {
		return Context{}, false
	}
	p, ok := brain.Find(mem, filepath.Join(mem, brain.ProjectsDir, id), "")
	if !ok {
		return Context{}, false
	}
	return brainContext(p), true
}

// ProjectDir is the project's own directory: the manifest's folder, or the
// checkout root when there is no manifest. "" when this machine has none.
func (c Context) ProjectDir() string {
	if c.ManifestPath != "" {
		return filepath.Dir(c.ManifestPath)
	}
	return c.Root
}

// ProjectID is the folder name in the shared memory, "" for a memory that
// lives elsewhere.
func (c Context) ProjectID() string {
	mem := GlobalMemory()
	if mem == "" || c.Layer != LayerProject {
		return ""
	}
	rel, ok := brain.Within(mem, c.MemoryPath)
	if !ok || filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel))) != brain.ProjectsDir {
		return ""
	}
	return filepath.Base(filepath.FromSlash(rel))
}

// ConsumerBase is the directory `consumers:` entries are relative to: the
// memory as the project sees it, never its place in the shared repository.
func (c Context) ConsumerBase() string {
	if rel := c.Data.Str("memory_path"); c.ManifestPath != "" && rel != "" {
		return MemoryPathFor(c.ManifestPath, rel)
	}
	if c.ManifestPath == "" && c.Root != "" {
		return filepath.Join(c.Root, ".memory")
	}
	return c.MemoryPath
}

// ManifestMemory is the memory folder a manifest means on this machine.
func ManifestMemory(manifestPath string, data Manifest) string {
	return sharedMemoryPath(manifestPath, data.Str("project"), MemoryPathFor(manifestPath, data.Str("memory_path")))
}

// InShared reports whether a memory folder is part of the shared repository
// (a project folder in it, not its root).
func InShared(memory string) bool {
	mem := GlobalMemory()
	if mem == "" {
		return false
	}
	_, inside := brain.Within(mem, memory)
	return inside
}

// sharedMemoryPath corrects a manifest's memory path for the shared memory. A
// folder that is absent on this machine is linked inside the project, or used
// directly when that is not possible; a link left pointing at another
// project's folder is bypassed.
func sharedMemoryPath(manifestPath, name, memory string) string {
	mem := GlobalMemory()
	if mem == "" {
		return memory
	}
	root := filepath.Dir(manifestPath)
	if _, err := os.Stat(memory); err == nil {
		if rel, inside := brain.Within(mem, memory); inside {
			if p, ok := brain.Lookup(mem, root, ""); ok && rel != brain.ProjectsDir+"/"+p.ID {
				return p.Dir
			}
			if id, inProjects := strings.CutPrefix(rel, brain.ProjectsDir+"/"); inProjects {
				brain.Record(root, id)
			}
		}
		return memory
	}
	p, ok := brain.Lookup(mem, root, name)
	if !ok {
		return memory
	}
	brain.Record(root, p.ID)
	if rel, err := filepath.Rel(root, memory); err == nil && filepath.IsLocal(rel) && rel != "." {
		if brain.Link(p, memory) == nil {
			return memory
		}
		if _, err := os.Lstat(memory); err == nil {
			return memory // something else is there: not ours to replace
		}
	}
	return p.Dir
}
