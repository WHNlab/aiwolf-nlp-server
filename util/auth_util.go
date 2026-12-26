package util

import (
	"errors"
	"log/slog"

	"github.com/golang-jwt/jwt/v5"
)

// MinSecretLength は HS256 の鍵長の下限（RFC 7518 3.2 がハッシュ出力と同じ256bit以上を要求する）。
const MinSecretLength = 32

func parseClaims(secret string, tokenString string) (jwt.MapClaims, bool) {
	// golang-jwt は空鍵の署名も検証に通すため、ここで拒否する。
	if secret == "" {
		slog.Warn("秘密鍵が空のためトークンを検証できません")
		return nil, false
	}
	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (any, error) {
		if _, exists := token.Method.(*jwt.SigningMethodHMAC); !exists {
			return nil, errors.New("unexpected signing method")
		}
		return []byte(secret), nil
	})
	if err != nil {
		slog.Warn("トークンの検証に失敗しました", "error", err)
		return nil, false
	}
	if !token.Valid {
		slog.Warn("トークンの有効期限が切れています")
		return nil, false
	}
	claims, exists := token.Claims.(jwt.MapClaims)
	if !exists {
		slog.Warn("クレームの取得に失敗しました")
	}
	return claims, exists
}

// IsSignedPlayerToken はチーム名が判明する前に、署名と role だけを検証する。
func IsSignedPlayerToken(secret string, tokenString string) bool {
	claims, ok := parseClaims(secret, tokenString)
	return ok && claims["role"] == "PLAYER"
}

func IsValidPlayerToken(secret string, tokenString string, team string) bool {
	slog.Info("参加者トークンを検証します", "team", team)
	claims, ok := parseClaims(secret, tokenString)
	return ok && claims["role"] == "PLAYER" && claims["team"] == team
}

func IsValidReceiver(secret string, tokenString string) bool {
	slog.Info("閲覧者トークンを検証します")
	claims, ok := parseClaims(secret, tokenString)
	return ok && claims["role"] == "RECEIVER"
}
