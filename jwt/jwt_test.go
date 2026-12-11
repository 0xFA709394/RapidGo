package jwt

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type testClaims struct {
	User string `json:"uid"`
	RegisteredClaims
}

func signed(t *testing.T, claims Claims, secret string, method SigningMethod) string {
	t.Helper()
	token, err := NewWithClaims(method, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestSignAndParse(t *testing.T) {
	claims := &testClaims{User: "alice", RegisteredClaims: RegisteredClaims{
		Issuer: "rapidgo", Audience: ClaimStrings{"orders"}, Subject: "alice",
		IssuedAt: NewNumericDate(time.Now()), ExpiresAt: NewNumericDate(time.Now().Add(time.Hour)),
	}}
	tokenString := signed(t, claims, "secret", SigningMethodHS256)
	parsedClaims := &testClaims{}
	token, err := ParseWithClaims(tokenString, parsedClaims, func(token *Token) (any, error) {
		if _, ok := token.Method.(*SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected method")
		}
		if token.Header["alg"] != "HS256" {
			return nil, errors.New("bad alg")
		}
		return []byte("secret"), nil
	}, WithIssuer("rapidgo"), WithAudience("orders"))
	if err != nil || !token.Valid || parsedClaims.User != "alice" || parsedClaims.Subject != "alice" {
		t.Fatalf("parse = %+v, %+v, %v", token, parsedClaims, err)
	}
	if _, err := ParseWithClaims(tokenString, &testClaims{}, func(*Token) (any, error) { return []byte("wrong"), nil }); err == nil {
		t.Fatal("wrong secret should fail")
	}
	if _, err := ParseWithClaims(tokenString, &testClaims{}, func(*Token) (any, error) { return []byte("secret"), nil }, WithIssuer("other")); err == nil {
		t.Fatal("wrong issuer should fail")
	}
	if _, err := ParseWithClaims(tokenString, &testClaims{}, func(*Token) (any, error) { return []byte("secret"), nil }, WithAudience("other")); err == nil {
		t.Fatal("wrong audience should fail")
	}
}

func TestClaimsValidation(t *testing.T) {
	now := time.Now()
	expired := &testClaims{RegisteredClaims: RegisteredClaims{ExpiresAt: NewNumericDate(now.Add(-time.Minute))}}
	token := signed(t, expired, "secret", SigningMethodHS256)
	if _, err := ParseWithClaims(token, &testClaims{}, func(*Token) (any, error) { return []byte("secret"), nil }); err == nil {
		t.Fatal("expired should fail")
	}
	if _, err := ParseWithClaims(token, &testClaims{}, func(*Token) (any, error) { return []byte("secret"), nil }, WithLeeway(2*time.Minute)); err != nil {
		t.Fatalf("leeway should allow: %v", err)
	}
	future := &testClaims{RegisteredClaims: RegisteredClaims{NotBefore: NewNumericDate(now.Add(time.Hour))}}
	token = signed(t, future, "secret", SigningMethodHS256)
	if _, err := ParseWithClaims(token, &testClaims{}, func(*Token) (any, error) { return []byte("secret"), nil }); err == nil {
		t.Fatal("not-before should fail")
	}
}

func TestAlgorithms(t *testing.T) {
	for _, method := range []SigningMethod{SigningMethodHS256, SigningMethodHS384, SigningMethodHS512} {
		claims := &testClaims{User: "x", RegisteredClaims: RegisteredClaims{ExpiresAt: NewNumericDate(time.Now().Add(time.Hour))}}
		tokenString := signed(t, claims, "secret", method)
		parsed := &testClaims{}
		if _, err := ParseWithClaims(tokenString, parsed, func(*Token) (any, error) { return []byte("secret"), nil }); err != nil {
			t.Fatalf("%s: %v", method.Alg(), err)
		}
	}
	// none/unknown alg 被拒绝。
	header, _ := json.Marshal(map[string]any{"alg": "none", "typ": "JWT"})
	payload, _ := json.Marshal(&testClaims{User: "x"})
	parts := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
	if _, err := ParseWithClaims(parts, &testClaims{}, func(*Token) (any, error) { return []byte("secret"), nil }); err == nil {
		t.Fatal("none alg should fail")
	}
}

func TestKeyIDAndClaimStrings(t *testing.T) {
	claims := &testClaims{User: "alice", RegisteredClaims: RegisteredClaims{
		Audience: ClaimStrings{"a", "b"}, ExpiresAt: NewNumericDate(time.Now().Add(time.Hour)),
	}}
	token := NewWithClaims(SigningMethodHS256, claims)
	token.Header["kid"] = "k1"
	tokenString, err := token.SignedString([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	parsedClaims := &testClaims{}
	if _, err := ParseWithClaims(tokenString, parsedClaims, func(token *Token) (any, error) {
		if token.Header["kid"] != "k1" {
			return nil, errors.New("kid missing")
		}
		return []byte("secret"), nil
	}); err != nil || len(parsedClaims.Audience) != 2 {
		t.Fatalf("key id = %v", err)
	}
	var single ClaimStrings
	if err := json.Unmarshal([]byte(`"orders"`), &single); err != nil || len(single) != 1 || single[0] != "orders" {
		t.Fatalf("single aud = %v, %v", single, err)
	}
	data, _ := json.Marshal(ClaimStrings{"orders"})
	if string(data) != `["orders"]` {
		t.Fatalf("marshal aud = %s", data)
	}
	if strings.TrimSpace(tokenString) == "" {
		t.Fatal("empty token")
	}
}
