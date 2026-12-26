package fsops

import (
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"platrium/internal/apperr"
)

var (
	// ErrNotFound means the item does not exist or is not visible to the
	// caller. The two are deliberately indistinguishable.
	ErrNotFound = apperr.ErrNotFound
	// ErrForbidden means the caller can see the item but lacks the capability
	// the operation needs.
	ErrForbidden = apperr.ErrForbidden
	// ErrConflict means the request lost a race, such as committing a new version
	// of a file that changed since the version it was made from.
	ErrConflict = apperr.ErrConflict
	// ErrInvalid means the request is well-formed but not allowed, such as
	// moving a folder into its own subtree.
	ErrInvalid = apperr.ErrInvalid
	// ErrStorageFull means there is no room for what was to be added.
	ErrStorageFull = apperr.ErrStorageFull
)

// maxNameLen is the longest file or folder name, in characters.
const maxNameLen = 255

// CleanName validates a file or folder name and returns it in the form that is
// stored: Unicode NFC, so a name typed on macOS (which decomposes accents) and
// elsewhere is the same string. Names are not unique within a folder; items
// are addressed by ID.
func CleanName(name string) (string, error) {
	name = norm.NFC.String(name)
	switch {
	case name == "":
		return "", fmt.Errorf("%w: a name cannot be empty", ErrInvalid)
	case name == "." || name == "..":
		return "", fmt.Errorf("%w: %q is not a usable name", ErrInvalid, name)
	case utf8.RuneCountInString(name) > maxNameLen:
		return "", fmt.Errorf("%w: a name cannot be longer than %d characters", ErrInvalid, maxNameLen)
	case !utf8.ValidString(name):
		return "", fmt.Errorf("%w: a name must be valid UTF-8", ErrInvalid)
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: a name cannot contain %q", ErrInvalid, string(r))
		}
	}
	return name, nil
}
