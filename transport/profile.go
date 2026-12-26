package transport

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/agentsession"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/gin-gonic/gin"
)

func (s *Server) playerStore() *store.Players {
	if s.roomManager == nil {
		return nil
	}
	return s.roomManager.Players
}

func profileError(c *gin.Context, err error) {
	if errors.Is(err, store.ErrPlayerAuth) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "戦績を読み書きできません。しばらくしてからお試しください"})
}

// 読み取り時にはセッションを作らない。表紙の読込と入室が重なると後着のCookieで席を失う。
func currentProfile(players *store.Players, token string) (store.Profile, error) {
	out, err := players.Profile(store.Device(token))
	if errors.Is(err, store.ErrPlayerAuth) {
		return store.Profile{}, nil
	}
	return out, err
}

func (s *Server) registerProfile(api *gin.RouterGroup) {
	players := s.playerStore()
	if players == nil {
		return
	}
	profile := api.Group("/profile", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	})
	profile.GET("", func(c *gin.Context) {
		token, _ := c.Cookie(sessionCookieName)
		out, err := currentProfile(players, token)
		if err != nil {
			profileError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	edit := profile.Group("", s.checkOrigin(), requireJSON(), newIPRateLimiter(30, time.Minute).middleware(s, "戦績の操作が多すぎます。しばらくお待ちください"))
	edit.POST("/recovery", func(c *gin.Context) {
		sess := s.session(c)
		if sess == nil {
			return
		}
		key, err := players.IssueRecovery(store.Device(sess.Token))
		if err != nil {
			profileError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"recovery_code": key})
	})
	edit.POST("/stats-key", func(c *gin.Context) {
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Enabled == nil {
			jsonError(c, room.ErrInvalidInput)
			return
		}
		sess := s.session(c)
		if sess == nil {
			return
		}
		key, err := players.SetReader(store.Device(sess.Token), *in.Enabled)
		if err != nil {
			profileError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"stats_key": key})
	})
	edit.POST("/restore", func(c *gin.Context) {
		var in struct {
			Code string `json:"code"`
		}
		if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.Code) == "" {
			jsonError(c, room.ErrInvalidInput)
			return
		}
		device, _ := c.Cookie(sessionCookieName)
		if device != "" {
			if sess := s.roomManager.Session(device); sess != nil && s.roomManager.HasActiveSeatOrHost(sess) {
				c.JSON(http.StatusConflict, gin.H{"error": "参加・主催中のルームを終了するか退室してから復旧してください"})
				return
			}
			current, err := currentProfile(players, device)
			if err != nil {
				profileError(c, err)
				return
			}
			if !current.HasRecovery && current.Games+current.Substituted > 0 {
				c.JSON(http.StatusConflict, gin.H{"error": "現在の戦績に戻れるよう、先に復旧コードを発行・保管してください"})
				return
			}
		}
		sess, replacement, err := s.roomManager.RestorePlayer(strings.TrimSpace(in.Code))
		if err != nil {
			profileError(c, err)
			return
		}
		s.setSessionCookie(c, sess)
		c.JSON(http.StatusOK, gin.H{"recovery_code": replacement})
	})
}

// AIの権限は通算値の閲覧だけに限定する。Cookieやゲーム用sessionは使えない。
func (a agentAPI) stats(key string) (map[string]any, error) {
	if a.players == nil {
		return nil, agentsession.ErrAuth
	}
	stats, err := a.players.Read(key)
	if err != nil {
		return nil, agentsession.ErrAuth
	}
	return map[string]any{"stats": stats}, nil
}
