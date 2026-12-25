package transport

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
)

// maxWebBodySize はWeb APIのボディ上限。文字数検証の前に全体が展開されるのを防ぐ。
const maxWebBodySize = 64 * 1024

// normalizeAllowedOrigins は許可リストを検証し、比較できる形に揃える。
func normalizeAllowedOrigins(origins []string) ([]string, error) {
	var out []string
	for _, raw := range origins {
		origin := strings.TrimSuffix(raw, "/")
		u, err := url.Parse(origin)
		// 書き間違いは黙って拒否され続けるため、起動時に知らせる。
		if err != nil || u.Scheme == "" || u.Host == "" || strings.Contains(u.Host, "*") || !strings.EqualFold(origin, u.Scheme+"://"+u.Host) {
			return nil, fmt.Errorf("server.allowed_origins は scheme://host[:port] の形式で指定してください（*は使えません）: %q", raw)
		}
		out = append(out, origin)
	}
	return out, nil
}

func (s *Server) listedOrigin(origin string) bool {
	for _, allowed := range s.allowedOrigins {
		if strings.EqualFold(origin, allowed) {
			return true
		}
	}
	return false
}

// originAllowed は Origin なし・同一ホスト・許可リストのいずれかを認める。
// 公式エージェントの websocket-client は接続先と同じホストの Origin を送る。
func (s *Server) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	// 部分一致だと evil.example.com:8080 のような別オリジンを通してしまう。
	if u, err := url.Parse(origin); err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return s.listedOrigin(origin)
}

// cors は許可リストの Origin にだけ読み取りを許す。Cookie付きの読み取りは認めない。
func (s *Server) cors() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Add("Vary", "Origin")
		if origin := c.GetHeader("Origin"); origin != "" && s.listedOrigin(origin) {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization, Ngrok-Skip-Browser-Warning")
			c.Header("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// limitBody は先にボディを読み切り、どのハンドラでも超過を413にする。
func limitBody(limit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength == 0 {
			c.Next()
			return
		}
		var data []byte
		var err error
		if c.Request.ContentLength > limit {
			err = &http.MaxBytesError{Limit: limit}
		} else {
			data, err = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "リクエストが大きすぎます"})
			return
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "不正なリクエストです"})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(data))
		c.Request.ContentLength = int64(len(data))
		c.Next()
	}
}

// requireJSON はプリフライトなしで送れる形式のボディを拒否する。limitBody の後に使う。
func requireJSON() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength != 0 {
			mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
			if err != nil || mediaType != "application/json" {
				c.AbortWithStatusJSON(http.StatusUnsupportedMediaType, gin.H{"error": "Content-Type は application/json を指定してください"})
				return
			}
		}
		c.Next()
	}
}

// accessLog はクエリを出さない。token や seat_token がログに残るのを防ぐ。
func accessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		c.Next()
		slog.Info("リクエストを処理しました", "method", c.Request.Method, "path", path,
			"status", c.Writer.Status(), "latency", time.Since(start), "remote_ip", c.RemoteIP())
	}
}

// recovery は gin.Recovery の代わり。あちらは切断時にクエリと Cookie を含むリクエストを出力する。
func recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			var opErr *net.OpError
			if err, ok := v.(error); ok && errors.As(err, &opErr) && (errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)) {
				slog.Warn("クライアントとの接続が切れました", "path", c.Request.URL.Path, "error", err)
				c.Abort()
				return
			}
			slog.Error("リクエストの処理中にpanicが発生しました", "path", c.Request.URL.Path, "error", v, "stack", string(debug.Stack()))
			c.AbortWithStatus(http.StatusInternalServerError)
		}()
		c.Next()
	}
}
