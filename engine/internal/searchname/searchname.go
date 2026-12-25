// Package searchname simplifies names for searching.
package searchname

import (
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// maxLen is the size of the column, in characters. Some characters become several.
const maxLen = 255

// Of returns a name without what people don't type when they search: case, accents, and
// how a character is encoded. "Résumé.PDF" becomes "resume.pdf". Marks that make another
// letter, as in Japanese and Hindi, stay.
func Of(name string) string {
	key := norm.NFKD.String(cases.Fold().String(norm.NFKD.String(name)))
	key = strings.Map(func(r rune) rune {
		if r >= 0x300 && r <= 0x36f {
			return -1
		}
		return r
	}, key)
	key = norm.NFC.String(key)
	if r := []rune(key); len(r) > maxLen {
		key = string(r[:maxLen])
	}
	return strings.TrimSpace(key) // MySQL ignores spaces at the end, others don't
}
