package timer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fake struct {
	calls []string
	task  string
}

func (f *fake) run(name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case strings.Contains(line, "/Query") && f.task == "":
		return "", errors.New("not found")
	case strings.Contains(line, "/Query"):
		return f.task, nil
	case strings.Contains(line, "/Create"):
		raw, err := os.ReadFile(args[4])
		if err != nil || len(raw) < 2 || raw[0] != 0xff {
			return "", errors.New("task file")
		}
		var b strings.Builder
		for i := 2; i < len(raw); i += 2 {
			b.WriteByte(raw[i])
		}
		f.task = b.String()
	case strings.Contains(line, "/Delete"):
		f.task = ""
	}
	return "", nil
}

func (f *fake) wrote() bool {
	for _, c := range f.calls {
		if !strings.Contains(c, "/Query") {
			return true
		}
	}
	return false
}

func TestInstallAndRemove(t *testing.T) {
	job := Job{Exe: `C:\Users\A & B\ctx.exe`, Args: []string{"tick"}}
	for _, tc := range []struct {
		name    string
		install func(system, Job, bool) ([]string, error)
		remove  func(system, bool) ([]string, error)
	}{{"windows", installTask, removeTask}, {"systemd", installSystemd, removeSystemd}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{}
			s := system{configDir: t.TempDir(), user: `PC\me`, run: f.run}
			if r, err := tc.install(s, job, true); err != nil || f.wrote() || !strings.HasPrefix(r[0], "+") {
				t.Fatalf("dry run: %v %v %v", r, err, f.calls)
			}
			if files, _ := filepath.Glob(filepath.Join(s.configDir, "*")); len(files) != 0 {
				t.Fatalf("dry run wrote %v", files)
			}
			if _, err := tc.install(s, job, false); err != nil || !f.wrote() {
				t.Fatalf("install: %v", err)
			}
			if r, err := tc.install(s, job, false); err != nil || !strings.HasPrefix(r[0], "=") {
				t.Errorf("second install: %v %v", r, err)
			}
			other := job
			other.Exe = `D:\ctx.exe`
			if r, err := tc.install(s, other, false); err != nil || strings.HasPrefix(r[0], "=") {
				t.Errorf("changed command: %v %v", r, err)
			}
			if r, err := tc.remove(s, false); err != nil || !strings.HasPrefix(r[0], "-") {
				t.Errorf("remove: %v %v", r, err)
			}
			if r, err := tc.remove(s, false); err != nil || !strings.HasPrefix(r[0], "=") {
				t.Errorf("second remove: %v %v", r, err)
			}
		})
	}
	if x := taskXML(job, "me"); !strings.Contains(x, "conhost.exe") || !strings.Contains(x, "A &amp; B") {
		t.Errorf("xml: %s", x)
	}
}
