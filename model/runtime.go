package model

import (
	"log/slog"
	"os"
	"strconv"
)

// 環境変数でhost/portを上書きする。コンテナ実行で設定ファイルを編集せずに差し替えるための
// 仕組み。未設定時は設定ファイルの値が使われる。
func (c *Config) ApplyEnvOverrides() {
	if v := os.Getenv("PUBLIC_WEB_URL"); v != "" {
		c.Server.Web.PublicURL = v
	}
	if v := os.Getenv("PUBLIC_WS_URL"); v != "" {
		c.Server.WebSocket.PublicURL = v
	}
	if v := os.Getenv("HOST"); v != "" {
		c.Server.WebSocket.Host = v
	}
	if v := os.Getenv("PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			c.Server.WebSocket.Port = p
		} else {
			slog.Warn("PORTの解析に失敗しました", "value", v, "error", err)
		}
	}
	if v := os.Getenv("WEB_HOST"); v != "" {
		c.Server.Web.Host = v
	}
	if v := os.Getenv("WEB_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			c.Server.Web.Port = p
		} else {
			slog.Warn("WEB_PORTの解析に失敗しました", "value", v, "error", err)
		}
	}
}
