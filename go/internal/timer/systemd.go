package timer

import (
	"os"
	"path/filepath"
	"strings"
)

func systemdUnits(job Job) map[string]string {
	quote := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
	}
	command := quote(job.Exe)
	for _, a := range job.Args {
		command += " " + quote(a)
	}
	return map[string]string{
		name + ".service": "[Unit]\nDescription=Keeps the shared memory in step with your other computers\n\n" +
			"[Service]\nType=oneshot\nExecStart=" + command + "\nTimeoutStartSec=600\nNice=10\n",
		name + ".timer": "[Unit]\nDescription=Shared memory sync, every two minutes\n\n" +
			"[Timer]\nOnStartupSec=1min\nOnUnitInactiveSec=2min\nAccuracySec=15s\n\n" +
			"[Install]\nWantedBy=timers.target\n",
	}
}

func installSystemd(s system, job Job, dry bool) ([]string, error) {
	dir := filepath.Join(s.configDir, "systemd", "user")
	var report []string
	changed := false
	units := systemdUnits(job)
	for _, unit := range []string{name + ".service", name + ".timer"} {
		path := filepath.Join(dir, unit)
		if raw, err := os.ReadFile(path); err == nil && string(raw) == units[unit] {
			report = append(report, "= "+unit)
			continue
		}
		changed = true
		report = append(report, "+ "+unit)
		if dry {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return report, err
		}
		if err := os.WriteFile(path, []byte(units[unit]), 0o644); err != nil {
			return report, err
		}
	}
	if dry {
		return report, nil
	}
	steps := [][]string{{"--user", "enable", "--now", name + ".timer"}}
	if changed {
		steps = append([][]string{{"--user", "daemon-reload"}}, steps...)
	}
	for _, args := range steps {
		if out, err := s.run("systemctl", args...); err != nil {
			return append(report, "! systemctl: "+strings.TrimSpace(out)), err
		}
	}
	return report, nil
}

func removeSystemd(s system, dry bool) ([]string, error) {
	dir := filepath.Join(s.configDir, "systemd", "user")
	if _, err := os.Stat(filepath.Join(dir, name+".timer")); err != nil {
		return []string{"= zamanlayici yok"}, nil
	}
	report := []string{"- " + name + ".timer"}
	if dry {
		return report, nil
	}
	if out, err := s.run("systemctl", "--user", "disable", "--now", name+".timer"); err != nil {
		return append(report, "! systemctl: "+strings.TrimSpace(out)), err
	}
	for _, unit := range []string{name + ".timer", name + ".service"} {
		if err := os.Remove(filepath.Join(dir, unit)); err != nil && !os.IsNotExist(err) {
			return report, err
		}
	}
	_, _ = s.run("systemctl", "--user", "daemon-reload")
	return report, nil
}
