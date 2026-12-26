package timer

import (
	"encoding/xml"
	"os"
	"strings"
)

// taskXML describes the scheduled task. conhost --headless gives the console
// program a pseudo console instead of a window, so nothing flashes on screen;
// the git processes it starts inherit it.
func taskXML(job Job, user string) string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	args := `--headless "` + job.Exe + `"`
	for _, a := range job.Args {
		args += " " + a
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Keeps the shared memory in step with your other computers.</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Repetition><Interval>PT2M</Interval></Repetition>
      <Enabled>true</Enabled>
      <UserId>` + esc(user) + `</UserId>
    </LogonTrigger>
    <TimeTrigger>
      <Repetition><Interval>PT2M</Interval></Repetition>
      <StartBoundary>2020-01-01T00:00:00</StartBoundary>
      <Enabled>true</Enabled>
    </TimeTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(user) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <Hidden>true</Hidden>
    <ExecutionTimeLimit>PT10M</ExecutionTimeLimit>
    <Priority>7</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + esc(systemRoot()+`\System32\conhost.exe`) + `</Command>
      <Arguments>` + esc(args) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
}

func systemRoot() string {
	if r := os.Getenv("SystemRoot"); r != "" {
		return r
	}
	return `C:\Windows`
}

func installTask(s system, job Job, dry bool) ([]string, error) {
	want := taskXML(job, s.user)
	have, err := s.run("schtasks", "/Query", "/TN", name, "/XML", "ONE")
	if err == nil && sameTask(have, want) {
		return []string{"= zamanlanmis gorev kayitli: " + name}, nil
	}
	line := "+ zamanlanmis gorev: " + name + " (2 dakikada bir, penceresiz)"
	if err == nil {
		line = "↻ zamanlanmis gorev guncellendi: " + name
	}
	if dry {
		return []string{line}, nil
	}
	f, err := os.CreateTemp("", "task-*.xml")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(utf16LE(want))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if out, err := s.run("schtasks", "/Create", "/TN", name, "/XML", f.Name(), "/F"); err != nil {
		return []string{"! gorev kaydedilemedi: " + strings.TrimSpace(out)}, err
	}
	return []string{line}, nil
}

// sameTask compares what we set; the scheduler adds elements of its own.
func sameTask(have, want string) bool {
	return field(have, "Arguments") == field(want, "Arguments") &&
		field(have, "Command") == field(want, "Command") && field(have, "Interval") == field(want, "Interval")
}

func field(doc, tag string) string {
	_, rest, _ := strings.Cut(doc, "<"+tag+">")
	value, _, _ := strings.Cut(rest, "</"+tag+">")
	return strings.NewReplacer("&#34;", `"`, "&quot;", `"`, "&amp;", "&").Replace(strings.TrimSpace(value))
}

func removeTask(s system, dry bool) ([]string, error) {
	if _, err := s.run("schtasks", "/Query", "/TN", name); err != nil {
		return []string{"= zamanlanmis gorev yok"}, nil
	}
	line := "- zamanlanmis gorev kaldirildi: " + name
	if dry {
		return []string{line}, nil
	}
	if out, err := s.run("schtasks", "/Delete", "/TN", name, "/F"); err != nil {
		return []string{"! gorev kaldirilamadi: " + strings.TrimSpace(out)}, err
	}
	return []string{line}, nil
}

func utf16LE(s string) []byte {
	out := []byte{0xff, 0xfe}
	for _, r := range s {
		if r > 0xffff {
			r -= 0x10000
			hi, lo := 0xd800+(r>>10), 0xdc00+(r&0x3ff)
			out = append(out, byte(hi), byte(hi>>8), byte(lo), byte(lo>>8))
			continue
		}
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}
