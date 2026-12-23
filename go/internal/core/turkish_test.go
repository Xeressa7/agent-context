package core

import (
	"strings"
	"testing"
)

func scoreQuery(query string, n Note) (Score, bool) {
	var words []string
	for _, w := range strings.Fields(query) {
		words = append(words, Fold(w))
	}
	phrase := Fold(strings.Join(strings.Fields(query), " "))
	return ScoreNote(n, words, phrase)
}

func TestTurkishSuffixedQueryFindsRoot(t *testing.T) {
	klavye := Note{RelPath: "facts/klavye.md", Title: "Klavye", Body: "Klavye kısayolları"}
	if s, ok := scoreQuery("klavyemin", klavye); !ok || s.Value <= 0 {
		t.Errorf("klavyemin -> klavye notu eşleşmeli, ok=%v score=%+v", ok, s)
	}

	masaustu := Note{RelPath: "facts/masaustu.md", Title: "Masaüstü", Body: "Masaüstü ayarları"}
	if s, ok := scoreQuery("masaüstüne", masaustu); !ok || s.Value <= 0 {
		t.Errorf("masaüstüne -> masaüstü notu eşleşmeli, ok=%v score=%+v", ok, s)
	}
}

func TestTurkishShortWordNeedsWholeWord(t *testing.T) {
	noise := Note{RelPath: "facts/servis.md", Title: "Servis", Body: "device evrak event kayıtları"}
	if s, ok := scoreQuery("ev", noise); ok {
		t.Errorf("kısa kelime 'ev' alt dizeyle eşleşmemeli: %+v", s)
	}

	ev := Note{RelPath: "facts/ev.md", Title: "Ev ağı", Body: "ev ağı kurulumu"}
	if s, ok := scoreQuery("ev", ev); !ok || s.Value <= 0 {
		t.Errorf("tam kelime 'ev' eşleşmeli, ok=%v score=%+v", ok, s)
	}
}

func TestTurkishKeepsTechnicalIdentifier(t *testing.T) {
	note := Note{RelPath: "facts/a.md", Body: "kod: `distinct_lab_names` burada"}
	s, ok := scoreQuery("distinct_lab_names", note)
	if !ok || s.Value != 60.0 {
		t.Errorf("teknik tanımlayıcı korunmalı: ok=%v score=%+v", ok, s)
	}
}

func TestTurkishArtificialRootDoesNotBreakExactTerm(t *testing.T) {
	terms := wordTerms("update")
	if len(terms) != 1 || terms[0] != "update" {
		t.Errorf("update yapay kök üretmemeli: %v", terms)
	}
	tech := Note{RelPath: "facts/a.md", Body: "kod: `update()` burada"}
	s, ok := scoreQuery("update", tech)
	if !ok || s.Value != 60.0 {
		t.Errorf("teknik tam terim puanı korunmalı: ok=%v score=%+v", ok, s)
	}
	noise := Note{RelPath: "facts/b.md", Body: "upda diye bir şey"}
	if s, ok := scoreQuery("update", noise); ok {
		t.Errorf("yapay kök 'upda' başka notu eşlememeli: %+v", s)
	}
}

func TestTurkishExactTermOutranksStem(t *testing.T) {
	exact := Note{RelPath: "facts/a.md", Title: "Klavyemin", Body: "x"}
	root := Note{RelPath: "facts/b.md", Title: "Klavye", Body: "x"}
	se, oke := scoreQuery("klavyemin", exact)
	sr, okr := scoreQuery("klavyemin", root)
	if !oke || !okr || se.Value <= sr.Value {
		t.Errorf("tam terim kök adayından üstün olmalı: exact=%+v root=%+v", se, sr)
	}
}

func TestTurkishStemNeedsBoundary(t *testing.T) {
	notes := []Note{
		{RelPath: "facts/a.md", Title: "Tasklavye", Body: "x"},
		{RelPath: "facts/b.md", Title: "Klavyex", Body: "x"},
	}
	for _, n := range notes {
		if s, ok := scoreQuery("klavyemin", n); ok {
			t.Errorf("ek adayı kelime içinde alt dizeyle eşleşmemeli: %q %+v", n.Title, s)
		}
	}
}

func TestTurkishEkranGoruntusuQuery(t *testing.T) {
	titled := Note{RelPath: "facts/ekran.md", Title: "Ekran görüntüsü", Body: "Ekran görüntüsü alma"}
	if s, ok := scoreQuery("ekran görüntüsünü", titled); !ok || s.Matched != 2 {
		t.Errorf("ekran sözcüğü kökü bulmalı: ok=%v score=%+v", ok, s)
	}
	root := Note{RelPath: "facts/goruntu.md", Title: "Görüntü", Body: "Görüntü ayarları"}
	if s, ok := scoreQuery("ekran görüntüsünü", root); !ok || s.Matched != 1 {
		t.Errorf("görüntüsünü kökü bulmalı: ok=%v score=%+v", ok, s)
	}
}
