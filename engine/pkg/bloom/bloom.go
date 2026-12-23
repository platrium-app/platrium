// Package bloom has a Bloom filter for hashes: a set that takes little memory, and
// sometimes says that it has something it doesn't.
package bloom

import (
	"encoding/binary"
	"math"
)

// Filter is a set of hashes. It never misses one that was added.
type Filter struct {
	bits   []uint64
	probes uint64
}

// New returns an empty filter. With n hashes in it, it is wrong about a share of
// falsePositives of those that aren't. With more, it is wrong more often.
func New(n int, falsePositives float64) *Filter {
	perHash := -math.Log(falsePositives) / (math.Ln2 * math.Ln2)
	words := int(math.Ceil(float64(max(n, 1)) * perHash / 64))
	return &Filter{bits: make([]uint64, words), probes: uint64(math.Round(perHash * math.Ln2))}
}

// Add adds a cryptographic hash of at least 16 bytes, such as SHA-256. Its bits
// are random already, so they aren't hashed again.
func (f *Filter) Add(hash []byte) {
	a, b := split(hash)
	for i := range f.probes {
		bit := (a + i*b) % f.size()
		f.bits[bit/64] |= 1 << (bit % 64)
	}
}

// Has says whether a hash was added. Yes may be wrong, no never is.
func (f *Filter) Has(hash []byte) bool {
	a, b := split(hash)
	for i := range f.probes {
		bit := (a + i*b) % f.size()
		if f.bits[bit/64]&(1<<(bit%64)) == 0 {
			return false
		}
	}
	return true
}

func (f *Filter) size() uint64 { return uint64(len(f.bits)) * 64 }

// split takes two numbers from a hash. The second is odd, so that adding it again
// and again leads to different bits.
func split(hash []byte) (a, b uint64) {
	return binary.LittleEndian.Uint64(hash), binary.LittleEndian.Uint64(hash[8:]) | 1
}
