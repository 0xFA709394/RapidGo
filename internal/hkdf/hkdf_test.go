package hkdf

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"
)

func TestRFC5869(t *testing.T) {
	ikm := []byte{0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b, 0x0b}
	salt, _ := hex.DecodeString("000102030405060708090a0b0c")
	info, _ := hex.DecodeString("f0f1f2f3f4f5f6f7f8f9")
	prk := Extract(sha256.New, ikm, salt)
	wantPRK := "077709362c2e32df0ddc3f0dc47bba6390b6c73bb50f9c3122ec844ad7c2b3e5"
	if hex.EncodeToString(prk) != wantPRK {
		t.Fatalf("prk = %x", prk)
	}
	out := make([]byte, 42)
	if _, err := io.ReadFull(Expand(sha256.New, prk, info), out); err != nil {
		t.Fatal(err)
	}
	want := "3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865"
	if hex.EncodeToString(out) != want {
		t.Fatalf("okm = %x", out)
	}
}
