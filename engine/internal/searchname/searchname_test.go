package searchname

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOf(t *testing.T) {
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
		"ΟΔΟΣ":                    Of("οδος"),
		"İstanbul":                "istanbul",
		"ﬁle Ａ":                   "file a",
		"한국어":                     "한국어",
		"\u1112\u1161\u11ab":      "한",
		"が":                       "が", // another letter than か
		"か\u3099":                 "が",
		"100% _done_ \U0001F600!": "100% _done_ \U0001F600!",
	} {
		if got := Of(name); got != want {
			t.Errorf("Of(%q) = %q, want %q", name, got, want)
		}
		if again := Of(Of(name)); again != Of(name) {
			t.Errorf("%q changes again to %q", Of(name), again)
		}
	}
	if n := utf8.RuneCountInString(Of(strings.Repeat("\ufdfa", 255))); n != maxLen {
		t.Errorf("a name of %d characters doesn't fit", n)
	}
}
