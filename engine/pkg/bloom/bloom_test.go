package bloom

import (
	"crypto/sha256"
	"encoding/binary"
	"testing"
)

func hash(n int) []byte {
	sum := sha256.Sum256(binary.LittleEndian.AppendUint64(nil, uint64(n)))
	return sum[:]
}

func TestFilter(t *testing.T) {
	const n = 20_000
	f := New(n, 0.001)
	for i := range n {
		f.Add(hash(i))
	}
	for i := range n {
		if !f.Has(hash(i)) {
			t.Fatalf("%d is missing", i)
		}
	}
	wrong := 0
	for i := range 100_000 {
		if f.Has(hash(n + i)) {
			wrong++
		}
	}
	if wrong > 200 { // 100 expected
		t.Errorf("wrong %d times out of 100000", wrong)
	}
	if New(0, 0.001).Has(hash(1)) {
		t.Error("an empty filter has something")
	}
}
