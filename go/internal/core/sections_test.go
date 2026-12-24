package core

import (
	"strings"
	"testing"
)

const layered = "Giris.\n\n## Geçerli\n\nAynı seviye serbest.\n\n### Ayrinti\n\nmin engel.\n\n" +
	"## Tarihçe\n\n- 2026-10-04: aynı seviye ENGEL (artis_yok)\n\n### eski alt baslik\n\neski govde\n\n" +
	"## Kod\n\n`app/x.py`\n"

func TestCurrentBodyDropsHistory(t *testing.T) {
	got := CurrentBody(layered)
	for _, gone := range []string{"artis_yok", "eski govde", "## Tarihçe"} {
		if strings.Contains(got, gone) {
			t.Errorf("tarihce kalmamali (%q):\n%s", gone, got)
		}
	}
	for _, kept := range []string{"Aynı seviye serbest", "min engel", "## Kod", "app/x.py", "Giris"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q kalmali:\n%s", kept, got)
		}
	}
	// Başlık katlanarak eşleşir: büyük harf, aksansız ve İngilizce.
	for _, h := range []string{"## TARİHÇE", "## Tarihce (eski kararlar)", "## History"} {
		if strings.Contains(CurrentBody("a\n"+h+"\nx-gizli\n## Sonra\ny\n"), "x-gizli") {
			t.Errorf("%q tarihce sayilmali", h)
		}
	}
	// Seviye 3 "Tarihçe" bir alt başlıktır, bölüm değil.
	if !strings.Contains(CurrentBody("## A\n### Tarihçe\nkalir\n"), "kalir") {
		t.Error("### Tarihçe bolum sayilmamali")
	}
	if body := "duz not\n"; CurrentBody(body) != body {
		t.Error("bolumsuz not aynen donmeli")
	}
}

func TestHasCurrentSectionAndHeadings(t *testing.T) {
	if !HasCurrentSection(layered) || HasCurrentSection("## Kod\nx\n") {
		t.Error("Geçerli bolumu tanima hatali")
	}
	if !HasCurrentSection("## Current\nx\n") || !HasCurrentSection("## GECERLI DURUM\nx\n") {
		t.Error("katlanmis/ingilizce Geçerli tanınmalı")
	}
	h := strings.Join(Headings(layered), "|")
	if h != "Geçerli|Ayrinti|Kod" {
		t.Errorf("basliklar (tarihce haric) = %q", h)
	}
}

func TestFencedCodeBlocksAreNotSectionBoundaries(t *testing.T) {
	body := "## Geçerli\n" +
		"```\n" +
		"## Tarihçe\n" +
		"kod-tarihce\n" +
		"## Geçerli kopya\n" +
		"```\n" +
		"## Son\n" +
		"~~~md\n" +
		"## Tarihçe\n" +
		"tilde-tarihce\n" +
		"~~~\n" +
		"son-satir\n"
	got := CurrentBody(body)
	for _, kept := range []string{"kod-tarihce", "tilde-tarihce", "## Son", "son-satir"} {
		if !strings.Contains(got, kept) {
			t.Errorf("fenced blok icindeki baslik bolum sayilmamali, %q kalmali:\n%s", kept, got)
		}
	}
	if HasCurrentSection("```\n## Geçerli\n```\n") {
		t.Error("fenced icindeki ## Geçerli bolum sayilmamali")
	}
	if !HasCurrentSection("```\n## Geçerli\n```\n## Geçerli\nx\n") {
		t.Error("fence sonrasi gercek ## Geçerli taninmali")
	}
	if h := strings.Join(Headings(body), "|"); h != "Geçerli|Son" {
		t.Errorf("fenced basliklar Headings'e girmemeli: %q", h)
	}
}

func TestFenceNeedsMatchingLengthAndChar(t *testing.T) {
	body := "## A\n" +
		"````\n" +
		"```\n" +
		"## Tarihçe\n" +
		"gizli-kod\n" +
		"````\n" +
		"## B\n" +
		"~~~\n" +
		"````\n" +
		"## Tarihçe\n" +
		"tilde-icinde\n" +
		"~~~\n" +
		"## C\n"
	got := CurrentBody(body)
	for _, kept := range []string{"gizli-kod", "tilde-icinde", "## C"} {
		if !strings.Contains(got, kept) {
			t.Errorf("uygun uzunlukta kapanis beklenirken %q kalmali:\n%s", kept, got)
		}
	}
	if h := strings.Join(Headings(body), "|"); h != "A|B|C" {
		t.Errorf("fence icindeki basliklar sizmamali: %q", h)
	}
}

func TestBacktickFenceInfoCannotContainBacktick(t *testing.T) {
	body := "```foo`\n" +
		"## Tarihçe\n" +
		"gercek-tarihce\n" +
		"## Son\n" +
		"kalir\n"
	got := CurrentBody(body)
	if strings.Contains(got, "gercek-tarihce") {
		t.Errorf("gecersiz backtick acilisi sonraki ## Tarihçe'yi gizlememeli:\n%s", got)
	}
	if !strings.Contains(got, "## Son") {
		t.Errorf("sonraki gercek baslik korunmali:\n%s", got)
	}
	if !HasCurrentSection("```foo`\n## Geçerli\nx\n") {
		t.Error("gecersiz backtick acilisindan sonraki ## Geçerli bolum sayilmali")
	}
	// Tilde fence'te info satirinda backtick serbesttir.
	if HasCurrentSection("~~~foo`\n## Geçerli\nx\n") {
		t.Error("tilde fence icindeki ## Geçerli bolum sayilmamali")
	}
}
