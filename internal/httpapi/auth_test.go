package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func testToken(secret []byte, c claims) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(c)
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(unsigned))
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestParseTokenRejectsTamperingAndExpiry(t *testing.T) {
	s := &Server{jwtSecret: []byte("test-secret")}
	valid := testToken(s.jwtSecret, claims{Sub: 7, Role: "customer", Expires: time.Now().Add(time.Minute).Unix()})
	if got, err := s.parseToken(valid); err != nil || got.Sub != 7 {
		t.Fatalf("valid token: %+v, %v", got, err)
	}
	if _, err := s.parseToken(valid + "x"); err == nil {
		t.Fatal("tampered token accepted")
	}
	expired := testToken(s.jwtSecret, claims{Sub: 7, Expires: time.Now().Add(-time.Minute).Unix()})
	if _, err := s.parseToken(expired); err == nil {
		t.Fatal("expired token accepted")
	}
}
