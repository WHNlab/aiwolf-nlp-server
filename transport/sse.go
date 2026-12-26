package transport

import (
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// プロキシのアイドルタイムアウトより短くする。書き込み失敗で、FINなしに消えた購読者も分かる。
const sseHeartbeatInterval = 25 * time.Second

// streamSSE は購読チャネルを閉じられるか切断されるまで配信する。
func streamSSE[T any](c *gin.Context, ch <-chan T, event string, data func(T) any) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("X-Accel-Buffering", "no")
	// イベントがなくても接続の成立がすぐ分かるよう、コメント行を先に送る。
	c.Writer.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(c.Writer, ": connected\n\n"); err != nil {
		return
	}
	c.Writer.Flush()
	heartbeat := time.NewTicker(sseHeartbeatInterval)
	defer heartbeat.Stop()
	c.Stream(func(io.Writer) bool {
		select {
		case payload, ok := <-ch:
			if !ok {
				return false
			}
			c.SSEvent(event, data(payload))
			return true
		case <-heartbeat.C:
			c.SSEvent("heartbeat", "{}")
			return true
		case <-c.Request.Context().Done():
			return false
		}
	})
}
