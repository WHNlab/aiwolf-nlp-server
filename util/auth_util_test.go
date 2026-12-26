package util

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"testing"
)

func TestEmptySecretRejected(t *testing.T) {
	// ライブラリを介さず、空鍵で署名したトークンを組み立てる。
	forge := func(payload string) string {
		enc := base64.RawURLEncoding.EncodeToString
		body := enc([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc([]byte(payload))
		mac := hmac.New(sha256.New, nil)
		mac.Write([]byte(body))
		return body + "." + enc(mac.Sum(nil))
	}
	player := forge(`{"role":"PLAYER","team":"a"}`)
	if IsValidPlayerToken("", player, "a") || IsSignedPlayerToken("", player) {
		t.Error("空鍵のPLAYERトークンが通りました")
	}
	if IsValidReceiver("", forge(`{"role":"RECEIVER"}`)) {
		t.Error("空鍵のRECEIVERトークンが通りました")
	}
}
