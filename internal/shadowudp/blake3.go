package shadowudp

import (
	"encoding/binary"
	"math/bits"
)

// The protocol hashes only inputs of one 64-byte block, so BLAKE3 is its
// compression function applied once, or twice to derive a key. A longer
// input is a programming error.

const (
	blake3ChunkStart  = 1 << 0
	blake3ChunkEnd    = 1 << 1
	blake3Root        = 1 << 3
	blake3Context     = 1 << 5
	blake3KeyMaterial = 1 << 6
)

var blake3IV = [8]uint32{0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19}

// blake3Block is the first 32 bytes of the output for input, with the
// chaining value cv.
func blake3Block(cv [8]uint32, input []byte, flags uint32) (out [8]uint32) {
	if len(input) > 64 {
		panic("shadowudp: input longer than one block")
	}
	var block [64]byte
	copy(block[:], input)
	var m [16]uint32
	for i := range m {
		m[i] = binary.LittleEndian.Uint32(block[4*i:])
	}
	v := [16]uint32{cv[0], cv[1], cv[2], cv[3], cv[4], cv[5], cv[6], cv[7], blake3IV[0], blake3IV[1], blake3IV[2], blake3IV[3],
		0, 0, uint32(len(input)), flags | blake3ChunkStart | blake3ChunkEnd | blake3Root}
	g := func(a, b, c, d int, x, y uint32) {
		v[a] += v[b] + x
		v[d] = bits.RotateLeft32(v[d]^v[a], -16)
		v[c] += v[d]
		v[b] = bits.RotateLeft32(v[b]^v[c], -12)
		v[a] += v[b] + y
		v[d] = bits.RotateLeft32(v[d]^v[a], -8)
		v[c] += v[d]
		v[b] = bits.RotateLeft32(v[b]^v[c], -7)
	}
	for range 7 {
		g(0, 4, 8, 12, m[0], m[1])
		g(1, 5, 9, 13, m[2], m[3])
		g(2, 6, 10, 14, m[4], m[5])
		g(3, 7, 11, 15, m[6], m[7])
		g(0, 5, 10, 15, m[8], m[9])
		g(1, 6, 11, 12, m[10], m[11])
		g(2, 7, 8, 13, m[12], m[13])
		g(3, 4, 9, 14, m[14], m[15])
		m = [16]uint32{m[2], m[6], m[3], m[10], m[7], m[0], m[4], m[13], m[1], m[11], m[12], m[5], m[9], m[14], m[15], m[8]}
	}
	for i := range out {
		out[i] = v[i] ^ v[i+8]
	}
	return out
}

func blake3Bytes(words [8]uint32) (out [32]byte) {
	for i, w := range words {
		binary.LittleEndian.PutUint32(out[4*i:], w)
	}
	return out
}

func blake3Sum(input []byte) [32]byte { return blake3Bytes(blake3Block(blake3IV, input, 0)) }

func blake3DeriveKey(context string, material []byte) [32]byte {
	return blake3Bytes(blake3Block(blake3Block(blake3IV, []byte(context), blake3Context), material, blake3KeyMaterial))
}
