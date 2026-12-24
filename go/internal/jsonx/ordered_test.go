package jsonx

import (
	"encoding/json"
	"strings"
	"testing"
)

// The file this package exists for is the user's own settings.json. The thing
// that must never happen is a rewrite that moves their keys around.
func TestKeyOrderSurvivesRoundTrip(t *testing.T) {
	input := `{
  "theme": "dark",
  "model": "opus",
  "permissions": {
    "allow": [
      "Bash(git:*)",
      "Read"
    ],
    "deny": []
  },
  "aaa_alphabetically_first": true,
  "zzz_last": 3
}`
	obj, err := Parse([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if out != input {
		t.Errorf("round trip changed the file:\n--- got ---\n%s\n--- want ---\n%s", out, input)
	}
}

func TestSetKeepsExistingPositionAndAppendsNew(t *testing.T) {
	obj, err := Parse([]byte(`{"a": 1, "b": 2}`))
	if err != nil {
		t.Fatal(err)
	}
	obj.Set("a", "degisti") // existing key: stays first
	obj.Set("c", "yeni")    // new key: goes last

	out, _ := Marshal(obj)
	want := "{\n  \"a\": \"degisti\",\n  \"b\": 2,\n  \"c\": \"yeni\"\n}"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Empty containers, numbers and unicode all have to render exactly the way
// Python's json.dumps(..., ensure_ascii=False, indent=2) renders them, because
// the two implementations are compared byte for byte.
func TestPythonCompatibleFormatting(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"bos nesne", `{"a":{}}`, "{\n  \"a\": {}\n}"},
		{"bos dizi", `{"a":[]}`, "{\n  \"a\": []\n}"},
		{"sayi bicimi korunur", `{"t":20}`, "{\n  \"t\": 20\n}"},
		{"bool ve null", `{"a":true,"b":null}`, "{\n  \"a\": true,\n  \"b\": null\n}"},
		{"unicode kacilmaz", `{"m":"ölçüldü"}`, "{\n  \"m\": \"ölçüldü\"\n}"},
		{"HTML kacilmaz", `{"m":"a & b < c"}`, "{\n  \"m\": \"a & b < c\"\n}"},
	} {
		obj, err := Parse([]byte(tc.input))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got, err := Marshal(obj)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s:\ngot:  %q\nwant: %q", tc.name, got, tc.want)
		}
	}
}

func TestNestedHelpersCreateOnDemand(t *testing.T) {
	obj := NewObject()
	list := obj.Object("hooks").Array("SessionStart")
	if len(list) != 0 {
		t.Fatalf("yeni dizi bos olmali, %d oge var", len(list))
	}
	entry := NewObject()
	entry.Set("type", "command")
	entry.Set("timeout", json.Number("20"))
	obj.Object("hooks").Set("SessionStart", append(list, entry))

	out, _ := Marshal(obj)
	for _, parca := range []string{`"hooks"`, `"SessionStart"`, `"type": "command"`, `"timeout": 20`} {
		if !strings.Contains(out, parca) {
			t.Errorf("cikti %q icermiyor:\n%s", parca, out)
		}
	}
}

// Kök nesneden sonra başka bir token gelirse belge geçerli değildir: `{} {}`
// ikinci nesneyi sessizce yutamaz. Sadece boşluk/EOF kabul edilir.
func TestParseRejectsTrailingTokens(t *testing.T) {
	if obj, err := Parse([]byte(`{"a": 1}`)); err != nil || obj == nil {
		t.Fatalf("tek nesne kabul edilmeli: %v", err)
	}
	if obj, err := Parse([]byte("{}\n  \t")); err != nil || obj == nil {
		t.Fatalf("sonda boşluk kabul edilmeli: %v", err)
	}
	for _, bad := range []string{`{"a": 1} {}`, `{"a": 1} çöp`, `{} 1`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q icin artık token hatası bekleniyordu", bad)
		}
	}
}

// ObjectStrict/ArrayStrict doğru tipte değeri olduğu gibi döndürür, yanlış
// tipte hata verip mevcut değeri ezmez, anahtar yoksa oluşturur.
func TestStrictHelpers(t *testing.T) {
	obj := NewObject()
	mevcutObje := NewObject()
	mevcutObje.Set("x", "korunur")
	obj.Set("nesne", mevcutObje)
	obj.Set("metin", "dokunma")
	mevcutDizi := []any{"a"}
	obj.Set("dizi", mevcutDizi)

	gotObje, err := obj.ObjectStrict("nesne")
	if err != nil || gotObje != mevcutObje {
		t.Errorf("doğru tipte aynı obje dönmeli: %v %v", gotObje, err)
	}
	if nested, err := obj.ObjectStrict("metin"); err == nil || nested != nil {
		t.Errorf("yanlış tipte hata beklenir: %v %v", nested, err)
	}
	if v, ok := obj.Get("metin"); !ok || v != "dokunma" {
		t.Errorf("ObjectStrict hata verince değeri değiştirmemeli: %v", v)
	}
	yeniObje, err := obj.ObjectStrict("yeni_nesne")
	if err != nil || yeniObje == nil {
		t.Errorf("eksik anahtar oluşturulmalı: %v %v", yeniObje, err)
	}
	if v, ok := obj.Get("yeni_nesne"); !ok || v != yeniObje {
		t.Errorf("oluşturulan obje kaydedilmeli: %v", v)
	}

	gotDizi, err := obj.ArrayStrict("dizi")
	if err != nil || len(gotDizi) != 1 || gotDizi[0] != "a" {
		t.Errorf("doğru tipte aynı dizi dönmeli: %v %v", gotDizi, err)
	}
	if list, err := obj.ArrayStrict("metin"); err == nil || list != nil {
		t.Errorf("yanlış tipte hata beklenir: %v %v", list, err)
	}
	if v, ok := obj.Get("metin"); !ok || v != "dokunma" {
		t.Errorf("ArrayStrict hata verince değeri değiştirmemeli: %v", v)
	}
	yeniDizi, err := obj.ArrayStrict("yeni_dizi")
	if err != nil || len(yeniDizi) != 0 {
		t.Errorf("eksik dizi boş oluşturulmalı: %v %v", yeniDizi, err)
	}
	if v, ok := obj.Get("yeni_dizi"); !ok {
		t.Errorf("oluşturulan dizi kaydedilmeli: %v", v)
	}
}

func TestBadInputIsAnError(t *testing.T) {
	for _, bad := range []string{`{ bu json degil`, `[1, 2]`, ``, `"sadece string"`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q icin hata bekleniyordu", bad)
		}
	}
}
