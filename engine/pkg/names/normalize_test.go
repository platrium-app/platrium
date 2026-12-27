package names

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalize(t *testing.T) {
	for name, want := range map[string]string{
		"Budget 2025.XLSX":        "budget 2025.xlsx",
		"Résumé.pdf":              "resume.pdf",
		"Re\u0301sume\u0301.pdf":  "resume.pdf",
		"STRASSE":                 "strasse",
		"Straße":                  "strasse",
		"Łódź":                    "lodz",
		"ØRE Ǿ":                   "ore o",
		"Đà Nẵng":                 "da nang",
		"Işık":                    "isik",
		"Ægir Œuvre Ǽ":            "aegir oeuvre ae",
		"Þórður Ħal":              "thordur hal",
		"Müller":                  "muller", // not "mueller"
		"हिन्दी":                  "हिन्दी",
		"ΟΔΟΣ":                    Normalize("οδος"),
		"İstanbul":                "istanbul",
		"ﬁle Ａ":                   "file a",
		"한국어":                     "한국어",
		"\u1112\u1161\u11ab":      "한",
		"が":                       "が", // another letter than か
		"か\u3099":                 "が",
		"100% _done_ \U0001F600!": "100% _done_ \U0001F600!",
	} {
		if got := Normalize(name); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", name, got, want)
		}
		if again := Normalize(Normalize(name)); again != Normalize(name) {
			t.Errorf("%q changes again to %q", Normalize(name), again)
		}
	}
	if n := utf8.RuneCountInString(Normalize(strings.Repeat("\ufdfa", 255))); n != maxLen {
		t.Errorf("a name of %d characters doesn't fit", n)
	}
}
