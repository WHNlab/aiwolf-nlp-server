package transport

import (
	"net/http"
	"runtime"
	"strings"

	"github.com/aiwolfdial/aiwolf-nlp-server/util"
	"github.com/gin-gonic/gin"
)

func (s *Server) buildRouter() *gin.Engine {
	router := gin.Default()
	router.Use(func(c *gin.Context) {
		c.Header("Server", "aiwolf-nlp-server/"+Version.Version+" "+runtime.Version()+" ("+runtime.GOOS+"; "+runtime.GOARCH+")")

		c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Ngrok-Skip-Browser-Warning")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	})

	router.GET("/ws", func(c *gin.Context) {
		s.handleConnections(c.Writer, c.Request)
	})

	// Web有効時はルームのゲームの役職・囁きが混ざるため、生データを配信しない。
	if !s.config.Server.Web.Enable {
		if s.config.RealtimeBroadcaster.Enable {
			s.serveRawFiles(router, "/realtime", s.config.RealtimeBroadcaster.OutputDir)
		}
		if s.config.TTSBroadcaster.Enable {
			s.serveRawFiles(router, "/tts", s.config.TTSBroadcaster.SegmentDir)
		}
	}
	if s.config.TTSBroadcaster.Enable {
		go s.ttsBroadcaster.Start()
	}

	s.registerAPI(router)
	return router
}

func (s *Server) serveRawFiles(router *gin.Engine, path string, dir string) {
	group := router.Group(path)
	if s.config.Server.Authentication.Enable {
		group.Use(s.receiverAuthMiddleware())
	}
	group.Static("/", dir)
}

// /realtime・/tts と REST API で共用する RECEIVER トークン検証。
func (s *Server) receiverAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.Query("token")
		if token == "" {
			token = strings.ReplaceAll(c.GetHeader("Authorization"), "Bearer ", "")
		}
		if token == "" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if !util.IsValidReceiver(s.secretKey, token) {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Next()
	}
}
