package shadowudp

import (
	"encoding/hex"
	"testing"
)

// The first values of the published BLAKE3 test vectors.
func TestBlake3(t *testing.T) {
	const context = "BLAKE3 2019-12-27 16:29:52 test vectors context"
	for _, c := range []struct {
		input             []byte
		hash, derivedWith string
	}{
		{nil, "af1349b9f5f9a1a6a0404dea36dcc9499bcb25c9adc112b7cc9a93cae41f3262", "2cc39783c223154fea8dfb7c1b1660f2ac2dcbd1c1de8277b0b0dd39b7e50d7d"},
		{[]byte{0}, "2d3adedff11b61f14c886e35afa036736dcd87a74d27b5c1510225d0f592e213", "b3e2e340a117a499c6cf2398a19ee0d29cca2bb7404c73063382693bf66cb06c"},
	} {
		if got := blake3Sum(c.input); hex.EncodeToString(got[:]) != c.hash {
			t.Errorf("hash of %d bytes: %x", len(c.input), got)
		}
		if got := blake3DeriveKey(context, c.input); hex.EncodeToString(got[:]) != c.derivedWith {
			t.Errorf("key from %d bytes: %x", len(c.input), got)
		}
	}
}
