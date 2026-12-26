package syncer

import (
	"os"
	"path/filepath"
	"strings"
)

// text=auto leaves files already stored with CRLF alone, so adding this rule
// does not rewrite the whole repository.
var metaLines = map[string][]string{
	".gitattributes": {"* text=auto eol=lf", "**/sessions/capture-log.jsonl merge=union", "profil/Son-Oturum.md merge=union"},
	".gitignore":     {"**/sessions/.pending/", "*.lck", ".ctx-*"},
}

// ensureMeta adds the rules every clone needs. Existing lines stay.
func ensureMeta(dir string) error {
	for name, want := range metaLines {
		path := filepath.Join(dir, name)
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		have := map[string]bool{}
		for _, l := range strings.Split(string(raw), "\n") {
			have[strings.TrimSpace(l)] = true
		}
		add := ""
		for _, l := range want {
			if !have[l] {
				add += l + "\n"
			}
		}
		if add == "" {
			continue
		}
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			add = "\n" + add
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(add)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
