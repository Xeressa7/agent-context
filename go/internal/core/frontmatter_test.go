package core

import "testing"

func TestFrontMatterBOMAndInlineComments(t *testing.T) {
	bom := "\ufeff---\ntitle: Gizli not\nvisibility: private\n---\ngovde\n"
	fm := ParseFrontMatter(bom)
	if fm["title"] != "Gizli not" {
		t.Errorf("BOM'lu baslik = %q, Gizli not bekleniyordu", fm["title"])
	}
	if !Private(fm) {
		t.Errorf("BOM'lu notta visibility: private korunmali (fail-open sizinti): %v", fm)
	}
	if got := SplitBody(bom); got != "govde\n" {
		t.Errorf("SplitBody(BOM) = %q, govde bekleniyordu", got)
	}

	comment := "---\ntitle: Not\nvisibility: private # gizli\nstatus: archived # eski\n---\n"
	fm = ParseFrontMatter(comment)
	if fm["visibility"] != "private" || !Private(fm) {
		t.Errorf("satir sonu yorumu visibility'yi dusurmemeli: %v", fm)
	}
	if status, _ := Validity(fm); status != StatusArchived {
		t.Errorf("satir sonu yorumu status: archived'i dusurmemeli: status=%q fm=%v", status, fm)
	}

	// '#' bosluksuz degerin parcasi olmali.
	if plain := ParseFrontMatter("---\ntitle: a#b\n---\n"); plain["title"] != "a#b" {
		t.Errorf("bosluksuz # yorum sayilmamali: %q", plain["title"])
	}
}

func TestFrontMatterClosingDelimiterIsWholeLine(t *testing.T) {
	notClosed := "---\ntitle: kapanmadi\n---not\nstatus: active\n"
	if fm := ParseFrontMatter(notClosed); len(fm) != 0 {
		t.Errorf("---not kapanis sayilmamali, alan bulunmamali: %v", fm)
	}
	if got := SplitBody(notClosed); got != notClosed {
		t.Errorf("kapanmamis frontmatter'da govde aynen donmeli: %q", got)
	}

	for _, text := range []string{
		"---\ntitle: x\n---   \ngovde",
		"---\ntitle: x\n---\r\ngovde",
	} {
		fm := ParseFrontMatter(text)
		if fm["title"] != "x" {
			t.Errorf("tam satir kapanis ayristirilmali (%q): %v", text, fm)
		}
		if got := SplitBody(text); got != "govde" {
			t.Errorf("SplitBody(%q) = %q, govde bekleniyordu", text, got)
		}
	}
}

func TestFrontMatterQuotesAndListCleanup(t *testing.T) {
	fm := ParseFrontMatter("---\n" +
		"description: 'a # b'\n" +
		"other: \"c # d\" # yorum\n" +
		"scope: [ a , b ] # yorum\n" +
		"tags: ['a # b', c] # yorum\n" +
		"---\n")
	if fm["description"] != "a # b" {
		t.Errorf("tirnakli degerde # korunmali: %q", fm["description"])
	}
	if fm["other"] != "c # d" {
		t.Errorf("tirnakli deger + dis yorum: %q", fm["other"])
	}
	if fm["scope"] != "a, b" {
		t.Errorf("liste bosluk/yorum temizligi = %q, 'a, b' bekleniyordu", fm["scope"])
	}
	if fm["tags"] != `"a # b", c` {
		t.Errorf("tirnakli liste ogesi tirnakli korunmali: %q", fm["tags"])
	}
	if got := SplitList(fm["tags"]); len(got) != 2 || got[0] != "a # b" || got[1] != "c" {
		t.Errorf("SplitList(tags) = %v, [a # b, c] bekleniyordu", got)
	}
	if got := SplitList(fm["scope"]); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("SplitList(scope) = %v, [a b] bekleniyordu", got)
	}
}

func TestFrontMatterEscapedQuotes(t *testing.T) {
	fm := ParseFrontMatter("---\n" +
		"title: \"He said \\\"hello\\\"\"\n" +
		"single: 'it''s fine'\n" +
		"---\n")
	if fm["title"] != `He said "hello"` {
		t.Errorf("kacisli cift tirnak = %q, He said \\\"hello\\\" bekleniyordu", fm["title"])
	}
	if fm["single"] != "it's fine" {
		t.Errorf("ciftlenmis tek tirnak = %q, it's fine bekleniyordu", fm["single"])
	}
}

func TestFrontMatterYAMLDoubleQuotedEscapes(t *testing.T) {
	fm := ParseFrontMatter("---\n" +
		"visibility: \"priva\\u0074e\"\n" +
		"status: \"archived\"\n" +
		"title: \"He said \\\"hello\\\"\"\n" +
		"path: \"a\\/b\"\n" +
		"tabbed: \"a\\tb\"\n" +
		"lined: \"a\\nb\"\n" +
		"cr: \"a\\rb\"\n" +
		"backslash: \"a\\\\b\"\n" +
		"unicode: \"\\U0001F600\"\n" +
		"surrogate: \"\\uD83D\\uDE00\"\n" +
		"weird: \"x\\qy\"\n" +
		"broken: \"x\\u12y\"\n" +
		"shortU: \"x\\uZZZZy\"\n" +
		"---\n")

	if fm["visibility"] != "private" {
		t.Errorf("priva\\u0074e = %q, private bekleniyordu", fm["visibility"])
	}
	if !Private(fm) {
		t.Errorf("priva\\u0074e -> Private true donmeli: %v", fm)
	}
	if status, _ := Validity(fm); status != StatusArchived {
		t.Errorf("status: \"archived\" = %q, archived bekleniyordu", status)
	}
	if fm["title"] != `He said "hello"` {
		t.Errorf("kacisli tirnak = %q, He said \\\"hello\\\" bekleniyordu", fm["title"])
	}
	if fm["path"] != "a/b" {
		t.Errorf("\\/ = %q, a/b bekleniyordu", fm["path"])
	}
	if fm["tabbed"] != "a\tb" {
		t.Errorf("\\t = %q, sekme bekleniyordu", fm["tabbed"])
	}
	if fm["lined"] != "a\nb" {
		t.Errorf("\\n = %q, yeni satir bekleniyordu", fm["lined"])
	}
	if fm["cr"] != "a\rb" {
		t.Errorf("\\r = %q, CR bekleniyordu", fm["cr"])
	}
	if fm["backslash"] != `a\b` {
		t.Errorf("\\\\ = %q, a\\b bekleniyordu", fm["backslash"])
	}
	if fm["unicode"] != "\U0001F600" {
		t.Errorf("\\U0001F600 = %q, grin bekleniyordu", fm["unicode"])
	}
	if fm["surrogate"] != "\U0001F600" {
		t.Errorf("surrogate pair = %q, grin bekleniyordu", fm["surrogate"])
	}
	if fm["weird"] != `x\qy` {
		t.Errorf("bilinmeyen kacis korunmali: %q", fm["weird"])
	}
	if fm["broken"] != `x\u12y` {
		t.Errorf("bozuk \\u kacisi korunmali: %q", fm["broken"])
	}
	if fm["shortU"] != `x\uZZZZy` {
		t.Errorf("gecersiz hex \\u kacisi korunmali: %q", fm["shortU"])
	}
}

func TestFrontMatterListApostropheAndCommaRoundTrip(t *testing.T) {
	fm := ParseFrontMatter("---\n" +
		"tags: [don't, other]\n" +
		"scope: ['alpha, beta']\n" +
		"---\n")
	tags := SplitList(fm["tags"])
	if len(tags) != 2 || tags[0] != "don't" || tags[1] != "other" {
		t.Errorf("kesme isaretli liste = %v, [don't other] bekleniyordu", tags)
	}
	scope := SplitList(fm["scope"])
	if len(scope) != 1 || scope[0] != "alpha, beta" {
		t.Errorf("virgullu tirnakli liste = %v, [alpha, beta] bekleniyordu", scope)
	}
}

func TestSplitListPreservesManifestShapes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"a, b", []string{"a", "b"}},
		{" server , worker ", []string{"server", "worker"}},
		{"don't, other", []string{"don't", "other"}},
	} {
		got := SplitList(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("SplitList(%q) = %v, %v bekleniyordu", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("SplitList(%q) = %v, %v bekleniyordu", tc.in, got, tc.want)
				break
			}
		}
	}
}
