package core

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// turkishSuffixes are folded (ASCII) inflectional endings. Every matching
// suffix yields a candidate stem alongside the original word, so a suffixed
// query can still reach a note that uses the bare root.
var turkishSuffixes = []string{
	"larindan", "lerinden", "larinda", "lerinde", "larini", "lerini",
	"larin", "lerin", "lardan", "lerden", "larda", "lerde", "lara", "lere",
	"lari", "leri", "lar", "ler",
	"imizden", "umuzden", "imizde", "umuzde", "imizi", "umuzu", "imizin", "umuzun",
	"inizden", "unuzden", "inizde", "unuzde", "inizi", "unuzu", "inizin", "unuzun",
	"imiz", "umuz", "iniz", "unuz",
	"sinin", "sunun", "sini", "sunu", "si", "su", "imin", "umun",
	"ndeki", "ndaki", "nden", "ndan", "nde", "nda",
	"nin", "nun", "min", "mun",
	"den", "dan", "ten", "tan",
	"de", "da", "te", "ta",
	"ne", "na", "ye", "ya",
	"nu", "ni",
	"dir", "dur", "tir", "tur",
	"iyorum", "uyorum", "iyorsun", "uyorsun",
	"iyor", "uyor", "acak", "ecek",
	"irim", "urum", "erim", "arum",
}

// minStemRunes keeps suffix matching from reducing words to noisy stubs.
const minStemRunes = 4

// wordTerms returns the query word plus any controlled Turkish stem. Words
// containing non-letters (identifiers, paths, numbers) stay untouched.
func wordTerms(word string) []string {
	if !lettersOnly(word) {
		return []string{word}
	}
	terms := []string{word}
	seen := map[string]bool{word: true}
	for _, suf := range turkishSuffixes {
		if !strings.HasSuffix(word, suf) {
			continue
		}
		stem := strings.TrimSuffix(word, suf)
		if utf8.RuneCountInString(stem) < minStemRunes {
			continue
		}
		// y/n/s/m buffer suffixes only attach to vowel-final stems.
		if strings.ContainsAny(suf[:1], "ynsm") && !endsVowel(stem) {
			continue
		}
		if !vowelHarmony(stem, suf) {
			continue
		}
		if strings.ContainsAny(suf[:1], "td") && !voicingOK(stem, suf[:1]) {
			continue
		}
		if !seen[stem] {
			seen[stem] = true
			terms = append(terms, stem)
		}
	}
	return terms
}

func lettersOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

func endsVowel(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return strings.ContainsRune("aeiou", r)
}

func endsVoiceless(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return strings.ContainsRune("pctkfhs", r)
}

func voicingOK(stem, first string) bool {
	if first == "t" {
		return endsVoiceless(stem)
	}
	return !endsVoiceless(stem)
}

func firstVowel(s string) rune {
	for _, r := range s {
		if strings.ContainsRune("aeiou", r) {
			return r
		}
	}
	return 0
}

func lastVowel(s string) rune {
	var out rune
	for _, r := range s {
		if strings.ContainsRune("aeiou", r) {
			out = r
		}
	}
	return out
}

// vowelHarmony approximates Turkish vowel harmony after ASCII folding: a/e are
// unambiguous, while i/o/u may stand for their front/back variants.
func vowelHarmony(stem, suffix string) bool {
	lv := lastVowel(stem)
	sv := firstVowel(suffix)
	if lv == 0 || sv == 0 {
		return false
	}
	switch lv {
	case 'a':
		return sv == 'a' || sv == 'i'
	case 'e':
		return sv == 'e' || sv == 'i'
	case 'i':
		return sv == 'a' || sv == 'e' || sv == 'i'
	case 'o', 'u':
		return sv == 'a' || sv == 'e' || sv == 'u'
	}
	return false
}

// containsStemWord matches a suffix-derived root at a word start. The rest of
// the word must start with another known suffix or end the word, so a root
// cannot match as a substring inside an unrelated word.
func containsStemWord(text, stem string) bool {
	if stem == "" {
		return false
	}
	for from := 0; from <= len(text)-len(stem); {
		i := strings.Index(text[from:], stem)
		if i < 0 {
			return false
		}
		i += from
		beforeOK := true
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:i])
			beforeOK = !isWordRune(r)
		}
		end := i + len(stem)
		afterOK := false
		if end >= len(text) {
			afterOK = true
		} else {
			r, _ := utf8.DecodeRuneInString(text[end:])
			if !isWordRune(r) {
				afterOK = true
			} else {
				j := end
				for j < len(text) {
					rr, sz := utf8.DecodeRuneInString(text[j:])
					if !isWordRune(rr) {
						break
					}
					j += sz
				}
				afterOK = startsWithSuffix(text[end:j])
			}
		}
		if beforeOK && afterOK {
			return true
		}
		from = end
	}
	return false
}

func startsWithSuffix(tail string) bool {
	for _, suf := range turkishSuffixes {
		if strings.HasPrefix(tail, suf) {
			return true
		}
	}
	return false
}

func isShortTerm(term string) bool {
	return utf8.RuneCountInString(term) <= 2
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// containsWholeWord requires non-word boundaries around a short term, so "ev"
// cannot match inside "device", "event" or "evrak".
func containsWholeWord(text, word string) bool {
	if word == "" {
		return false
	}
	for from := 0; from <= len(text)-len(word); {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		i += from
		beforeOK := true
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:i])
			beforeOK = !isWordRune(r)
		}
		afterOK := true
		end := i + len(word)
		if end < len(text) {
			r, _ := utf8.DecodeRuneInString(text[end:])
			afterOK = !isWordRune(r)
		}
		if beforeOK && afterOK {
			return true
		}
		from = i + len(word)
	}
	return false
}
