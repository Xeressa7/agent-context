package core

import "testing"

func TestFoldCapitalEszett(t *testing.T) {
	small := Fold("Straße")
	big := Fold("STRAẞE")
	ascii := Fold("STRASSE")
	if small != "strasse" || big != "strasse" || ascii != "strasse" {
		t.Errorf("eszett katlamasi: kucuk=%q buyuk=%q ascii=%q", small, big, ascii)
	}
	if small != big {
		t.Errorf("Fold(Straße) = Fold(STRAẞE) olmali: %q != %q", small, big)
	}
	if got := Fold("ẞ"); got != "ss" {
		t.Errorf("Fold(ẞ) = %q, ss bekleniyordu", got)
	}
}

func TestFoldTurkishStillPreserved(t *testing.T) {
	cases := map[string]string{
		"İSTANBUL": "istanbul",
		"IZGARA":   "izgara",
		"İ":        "i",
		"ı":        "i",
		"ŞĞÜÖÇ":    "sguoc",
	}
	for in, want := range cases {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}
