// Package names has helpers for the names of files, folders and drives.
package names

import (
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// maxLen is the size of the column, in characters. Some characters become several.
const maxLen = 255

// letters are those that Unicode doesn't take apart, but people type without.
var letters = strings.NewReplacer(
	"ł", "l", "ø", "o", "đ", "d", "ð", "d", "ħ", "h", "ı", "i", "æ", "ae", "œ", "oe", "þ", "th",
)

// Normalize returns a name without what people don't type when they search: case, accents, and
// how a character is encoded. "Résumé.PDF" becomes "resume.pdf", and "Łódź" "lodz". Marks that make another
// letter, as in Japanese and Hindi, stay.
func Normalize(name string) string {
	simple := norm.NFKD.String(cases.Fold().String(norm.NFKD.String(name)))
	simple = strings.Map(func(r rune) rune {
		if r >= 0x300 && r <= 0x36f {
			return -1
		}
		return r
	}, simple)
	simple = norm.NFC.String(letters.Replace(simple))
	if r := []rune(simple); len(r) > maxLen {
		simple = string(r[:maxLen])
	}
	return strings.TrimSpace(simple) // MySQL ignores spaces at the end, others don't
}
