package cli

import (
	"strings"
	"testing"
	"unicode/utf16"
)

// The samples are assembled from parts so that no scanner takes this file for
// a leak.
func TestFindSecrets(t *testing.T) {
	body := "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3z"
	jwt := "eyJhbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0" + "." + "dBjftJeZ4CVPmB92K27uhbUJU1p1r"
	for _, text := range []string{
		"GITHUB_TOKEN=ghp_" + body, "`ghp_" + body + "`", "github_pat_" + body + body, "gho_" + body,
		"anahtar sk-ant-" + "api03-" + body, "sk-" + body, "sk-proj-" + body, "AKIA" + "IOSFODNN7ABCDEFG",
		"access_token: " + body, "DB_PASSWORD=hunter2!", "export DB_PASSWORD='p4ss$word'", "**Parola:** Kedi1234",
		"sifre: elma123", "şifre = elma123", "ŞİFRE: Elma-2024x", "password: " + strings.Repeat("abcdefgh", 2),
		`{"client_secret": "` + body + `"}`, "Authorization: Bearer " + jwt, "bearer " + body, jwt,
		"-----BEGIN OPENSSH " + "PRIVATE KEY-----\nb3BlbnNzaC1rZXk", "-----BEGIN " + "PRIVATE KEY-----\nMIIE",
		"postgres://app:s3cr3tpw@db.example.com/x",
	} {
		if len(findSecrets(text)) == 0 {
			t.Errorf("missed: %s", text)
		}
	}
	for _, text := range []string{
		"Deployment ADMIN_SECRET ister; deger disarida yasar.", "ADMIN_SECRET: ortam degiskeni", "token: ${GITHUB_TOKEN}",
		"password: $DB_PASSWORD", "password: <buraya>", "token = os.environ['X']", "token: process.env.TOKEN", "api_key: ***",
		"api_key: YOUR_API_KEY_HERE", "ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", "sk-ant-...", "max_tokens: 200000", "token: 12.500",
		"token: 200k", "sifre: en az 8 karakter", "sifre: kullanici belirler", "secret: v2", "password: 2026-12-26",
		"token: refresh_token_service", "password: getpass()", "sk-learn-tabanli-siniflandirma-modeli", "https://github.com/me/repo",
		"`token`: istemci uretir", "parola: ****", "pwd: /home/me/x1", "token: https://x.example/a1b2c3d4e5",
		`sifre=gonder="x"`, `token=access_token="x"`,
	} {
		if hits := findSecrets(text); len(hits) != 0 {
			t.Errorf("false alarm (%s): %s", hits[0].rule, text)
		}
	}
}

func TestHandoffMasksTheSameNames(t *testing.T) {
	for _, text := range []string{"DB_PASSWORD=hunter2", "sifre: elma12 kullan", "Parola = elma12", "token: elma12"} {
		if got := redactPrompt(text); strings.Contains(got, "hunter2") || strings.Contains(got, "elma12") {
			t.Errorf("%q -> %q", text, got)
		}
	}
}

func TestSecretsInUTF16(t *testing.T) {
	text := "başlık\nparola: Kedi1234\n"
	for _, bom := range []bool{true, false} {
		var raw []byte
		if bom {
			raw = []byte{0xff, 0xfe}
		}
		for _, u := range utf16.Encode([]rune(text)) {
			raw = append(raw, byte(u), byte(u>>8))
		}
		got, ok := decodeText(raw)
		if !ok || got != text || len(findSecrets(got)) != 1 {
			t.Errorf("bom=%v: %q %v", bom, got, ok)
		}
	}
	if _, ok := decodeText([]byte{0, 1, 2, 0, 0, 0, 9, 0, 0, 0, 0, 7}); ok {
		t.Error("binary taken for text")
	}
}
