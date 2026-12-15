// SPDX-License-Identifier: AGPL-3.0-or-later

package link

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestKeyNormalizesCode(t *testing.T) {
	a, err := Key("k7qm-2xpa r9td")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Key("K7QM2XPAR9TD")
	if !bytes.Equal(a, b) {
		t.Fatal("the same code written two ways gave two keys")
	}
	for _, bad := range []string{"", "K7QM-2XPA", "K7QM-2XPA-R9TD-X"} {
		if _, err := Key(bad); err == nil {
			t.Errorf("Key(%q) took a code of the wrong length", bad)
		}
	}
}

// The firmware checks frames with mbedtls; this vector pins the format both use.
func TestSealVector(t *testing.T) {
	key, _ := Key("K7QM-2XPA-R9TD")
	if got := hex.EncodeToString(key); got != "3ce12bcea181874013ffc45fcbbd0fc8012998988466ea1e73f6f50aa74d6c37" {
		t.Fatalf("key = %s", got)
	}
	sealed, err := Seal(key, Frame{Nonce: "abc", Seq: 1, Now: 2})
	if err != nil {
		t.Fatal(err)
	}
	if mac := hex.EncodeToString(sealed[len(sealed)-MacLen:]); mac != "51bfef2ce445cfac4858144eb9c24b4a" {
		t.Fatalf("mac = %s", mac)
	}
	raw, ok := Open(key, sealed)
	if !ok || string(raw) != `{"n":"abc","s":1,"now":2}` {
		t.Fatalf("Open = %q, %v", raw, ok)
	}
	other, _ := Key("K7QM-2XPA-R9TE")
	if _, ok := Open(other, sealed); ok {
		t.Fatal("a frame opened with another code")
	}
	sealed[3] ^= 1
	if _, ok := Open(key, sealed); ok {
		t.Fatal("a changed frame opened")
	}
}

func TestChunks(t *testing.T) {
	msg := bytes.Repeat([]byte("0123456789"), 25) // 250 bytes
	for _, size := range []int{20, 100, 244, 251, 600} {
		cs := Chunks(msg, size)
		var got []byte
		for i, c := range cs {
			if len(c) > size {
				t.Fatalf("size %d: chunk %d has %d bytes", size, i, len(c))
			}
			first, last := c[0]&chunkFirst != 0, c[0]&chunkLast != 0
			if first != (i == 0) || last != (i == len(cs)-1) {
				t.Fatalf("size %d: chunk %d of %d flagged first=%v last=%v", size, i, len(cs), first, last)
			}
			got = append(got, c[1:]...)
		}
		if !bytes.Equal(got, msg) {
			t.Fatalf("size %d: chunks do not add up to the frame", size)
		}
	}
}
