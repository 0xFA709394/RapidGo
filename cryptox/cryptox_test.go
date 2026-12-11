package cryptox

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestCipherRoundTrip(t *testing.T) {
	key := testKey(t)
	c, err := NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, plaintext := range [][]byte{nil, {}, []byte("hello"), []byte("中文\x00binary")} {
		token, err := c.Encrypt(plaintext)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(token, "v1:") {
			t.Fatalf("token = %q", token)
		}
		got, err := c.Decrypt(token)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, plaintext) {
			t.Fatalf("decrypt = %q, want %q", got, plaintext)
		}
	}
	token1, _ := c.EncryptString("same")
	token2, _ := c.EncryptString("same")
	if token1 == token2 {
		t.Fatal("random nonce should produce different tokens")
	}
	text, err := c.DecryptString(token1)
	if err != nil || text != "same" {
		t.Fatalf("decrypt string = %q, %v", text, err)
	}
}

func TestCipherAAD(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	token, err := c.EncryptWithAAD([]byte("secret"), []byte("tenant:1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.DecryptWithAAD(token, []byte("tenant:1")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DecryptWithAAD(token, []byte("tenant:2")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong aad = %v", err)
	}
	if _, err := c.DecryptWithAAD(token, nil); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("missing aad = %v", err)
	}
}

func TestCipherInvalidTokens(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	token, _ := c.EncryptString("hello")
	cases := []string{
		"", "v1", "v2:" + token[3:], "v1:!!!", "v1:" + base64.RawURLEncoding.EncodeToString([]byte("short")),
		token + ":extra", strings.Replace(token, "v1:", "", 1),
	}
	for _, invalid := range cases {
		if _, err := c.Decrypt(invalid); err == nil {
			t.Fatalf("token %q should fail", invalid)
		}
	}
	// 篡改最后一个字符。
	tampered := token[:len(token)-1] + string(flipChar(token[len(token)-1]))
	if _, err := c.Decrypt(tampered); err == nil {
		t.Fatal("tampered token should fail")
	}
	other, _ := NewCipher(testKey(t))
	if _, err := other.Decrypt(token); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong key = %v", err)
	}
}

func flipChar(c byte) byte {
	if c == 'A' {
		return 'B'
	}
	return 'A'
}

func TestKeyParsing(t *testing.T) {
	key := testKey(t)
	for _, encoded := range []string{
		base64.StdEncoding.EncodeToString(key),
		base64.RawStdEncoding.EncodeToString(key),
		base64.URLEncoding.EncodeToString(key),
		base64.RawURLEncoding.EncodeToString(key),
	} {
		got, err := KeyFromBase64(encoded)
		if err != nil || !bytes.Equal(got, key) {
			t.Fatalf("decode %q: %v", encoded, err)
		}
	}
	if got, err := KeyFromHex(hex.EncodeToString(key)); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("hex decode: %v", err)
	}
	if _, err := KeyFromBase64("not-base64!"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("bad base64 = %v", err)
	}
	if _, err := KeyFromHex("abcd"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("bad hex = %v", err)
	}
	if _, err := NewCipher([]byte("short")); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("short key = %v", err)
	}
}

func TestKeyringRotation(t *testing.T) {
	k1, k2 := testKey(t), testKey(t)
	ring, err := NewKeyring("k1", map[string][]byte{"k1": k1})
	if err != nil {
		t.Fatal(err)
	}
	oldToken, err := ring.EncryptString("old")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(oldToken, "v1:k1:") {
		t.Fatalf("token = %q", oldToken)
	}
	if err := ring.AddKey("k2", k2, true); err != nil {
		t.Fatal(err)
	}
	if ring.PrimaryID() != "k2" {
		t.Fatalf("primary = %q", ring.PrimaryID())
	}
	newToken, err := ring.EncryptString("new")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(newToken, "v1:k2:") {
		t.Fatalf("new token = %q", newToken)
	}
	if got, err := ring.DecryptString(oldToken); err != nil || got != "old" {
		t.Fatalf("old token = %q, %v", got, err)
	}
	if got, err := ring.DecryptString(newToken); err != nil || got != "new" {
		t.Fatalf("new token = %q, %v", got, err)
	}
	if err := ring.RemoveKey("k2"); err == nil {
		t.Fatal("removing primary should fail")
	}
	if err := ring.RemoveKey("k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ring.DecryptString(oldToken); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("old token after removal = %v", err)
	}
	if err := ring.AddKey("k2", k2, false); err == nil {
		t.Fatal("duplicate key id should fail")
	}
	if err := ring.SetPrimary("missing"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("set missing primary = %v", err)
	}
	if got := ring.KeyIDs(); len(got) != 1 || got[0] != "k2" {
		t.Fatalf("key ids = %v", got)
	}
}

func TestKeyringValidation(t *testing.T) {
	key := testKey(t)
	cases := []struct {
		primary string
		keys    map[string][]byte
	}{
		{"", map[string][]byte{"": key}},
		{"bad:key", map[string][]byte{"bad:key": key}},
		{"missing", map[string][]byte{"k1": key}},
		{"k1", nil},
		{"k1", map[string][]byte{"k1": []byte("short")}},
	}
	for _, tc := range cases {
		if _, err := NewKeyring(tc.primary, tc.keys); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("case %+v error = %v", tc, err)
		}
	}
	if _, err := NewKeyring("k1", map[string][]byte{"k1": key}); err != nil {
		t.Fatal(err)
	}
}

func TestKeyringUnknownKeyAndFormat(t *testing.T) {
	ring, _ := NewKeyring("k1", map[string][]byte{"k1": testKey(t)})
	token, _ := ring.EncryptString("x")
	parts := strings.Split(token, ":")
	unknown := parts[0] + ":missing:" + parts[2]
	if _, err := ring.DecryptString(unknown); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key = %v", err)
	}
	for _, invalid := range []string{"", "v1", "v1:k1", "v2:k1:" + parts[2], "v1:k1:!!!"} {
		if _, err := ring.DecryptString(invalid); err == nil {
			t.Fatalf("token %q should fail", invalid)
		}
	}
}

func TestKeyringJSONAndAAD(t *testing.T) {
	ring, _ := NewKeyring("k1", map[string][]byte{"k1": testKey(t)})
	type payload struct {
		Name string `json:"name"`
		Age  int    `json:"age"`
	}
	token, err := ring.EncryptJSON(payload{Name: "alice", Age: 30})
	if err != nil {
		t.Fatal(err)
	}
	var got payload
	if err := ring.DecryptJSON(token, &got); err != nil || got.Name != "alice" || got.Age != 30 {
		t.Fatalf("json = %+v, %v", got, err)
	}
	aadToken, err := ring.EncryptWithAAD([]byte("x"), []byte("field:phone"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ring.DecryptWithAAD(aadToken, []byte("field:phone")); err != nil {
		t.Fatal(err)
	}
	if _, err := ring.DecryptWithAAD(aadToken, []byte("field:email")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("aad mismatch = %v", err)
	}
}

func TestConcurrentKeyring(t *testing.T) {
	ring, _ := NewKeyring("k1", map[string][]byte{"k1": testKey(t)})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				token, err := ring.EncryptString("value")
				if err != nil {
					t.Errorf("encrypt: %v", err)
					return
				}
				if _, err := ring.DecryptString(token); err != nil {
					t.Errorf("decrypt: %v", err)
					return
				}
				_ = ring.KeyIDs()
			}
		}()
	}
	wg.Wait()
}

func TestGenerateKey(t *testing.T) {
	a, err := GenerateKey()
	if err != nil || len(a) != KeySize {
		t.Fatalf("key = %d, %v", len(a), err)
	}
	b, _ := GenerateKey()
	if bytes.Equal(a, b) {
		t.Fatal("generated keys should differ")
	}
}
