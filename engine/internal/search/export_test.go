package search

import "testing"

// SetMaxWalk changes from when on shared items are wide.
func SetMaxWalk(t *testing.T, n int) {
	old := maxWalk
	maxWalk = n
	t.Cleanup(func() { maxWalk = old })
}
