// Package hkdf implements RFC 5869 HKDF with SHA-256/other hash constructors.
// It replaces the small subset of golang.org/x/crypto/hkdf used by webpush.
package hkdf

import (
	"crypto/hmac"
	"errors"
	"hash"
	"io"
)

// Extract returns a pseudorandom key from secret and salt.
func Extract(hashFunc func() hash.Hash, secret, salt []byte) []byte {
	if salt == nil {
		salt = make([]byte, hashFunc().Size())
	}
	mac := hmac.New(hashFunc, salt)
	_, _ = mac.Write(secret)
	return mac.Sum(nil)
}

// Expand returns a reader producing HKDF output keying material.
func Expand(hashFunc func() hash.Hash, pseudorandomKey, info []byte) io.Reader {
	return &reader{hash: hashFunc, prk: pseudorandomKey, info: info}
}

type reader struct {
	hash    func() hash.Hash
	prk     []byte
	info    []byte
	counter byte
	prev    []byte
	buffer  []byte
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.buffer) == 0 {
		if r.counter == 255 {
			return 0, errors.New("hkdf: too much output")
		}
		r.counter++
		mac := hmac.New(r.hash, r.prk)
		_, _ = mac.Write(r.prev)
		_, _ = mac.Write(r.info)
		_, _ = mac.Write([]byte{r.counter})
		r.prev = mac.Sum(nil)
		r.buffer = r.prev
	}
	n := copy(p, r.buffer)
	r.buffer = r.buffer[n:]
	return n, nil
}
