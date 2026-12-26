package transport

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"strings"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/gin-gonic/gin"
)

// ブラウザで縮小した画像だけを受け付ける。再エンコードでEXIFや末尾のデータを取り除く。
func decodeAvatar(encoded string) ([]byte, error) {
	if encoded == "" {
		return []byte{}, nil
	}
	prefix, data, ok := strings.Cut(encoded, ",")
	if !ok || prefix != "data:image/jpeg;base64" && prefix != "data:image/png;base64" {
		return nil, room.ErrInvalidInput
	}
	src, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, room.ErrInvalidInput
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil || prefix != "data:image/"+format+";base64" || cfg.Width < 1 || cfg.Width != cfg.Height || cfg.Width > 256 {
		return nil, room.ErrInvalidInput
	}
	picture, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, room.ErrInvalidInput
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, picture, &jpeg.Options{Quality: 88}); err != nil {
		return nil, room.ErrInvalidInput
	}
	return buf.Bytes(), nil
}

func (s *Server) handleAvatar(c *gin.Context) {
	r := s.roomParam(c)
	if r == nil {
		jsonError(c, room.ErrRoomNotFound)
		return
	}
	var body struct {
		Photo      *string `json:"photo"`
		Expression string  `json:"expression"`
	}
	if c.ShouldBindJSON(&body) != nil {
		jsonError(c, room.ErrInvalidInput)
		return
	}
	sess, _ := s.session(c)
	var photo []byte
	if body.Photo != nil {
		var err error
		photo, err = decodeAvatar(*body.Photo)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "写真を読み込めません。別の画像でお試しください"})
			return
		}
	}
	if err := s.roomManager.SetAvatar(r, sess, photo, body.Expression); err != nil {
		jsonError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) serveAvatar(c *gin.Context) {
	r := s.roomParam(c)
	if r != nil {
		if img := r.Avatar(c.Param("seat_id"), c.Param("photo_id")); len(img) != 0 {
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Cross-Origin-Resource-Policy", "same-origin")
			c.Data(http.StatusOK, "image/jpeg", img)
			return
		}
	}
	c.Status(http.StatusNotFound)
}
