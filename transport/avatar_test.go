package transport

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/stretchr/testify/require"
)

func avatarPNG(t *testing.T, width, height int) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))))
	buf.WriteString("元画像の付加情報")
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestAvatarValidation(t *testing.T) {
	for _, bad := range []string{"https://example.org/a.jpg", "data:image/svg+xml;base64,AA==", "data:image/jpeg;base64,broken",
		strings.Replace(avatarPNG(t, 16, 16), "png", "jpeg", 1), avatarPNG(t, 24, 20), avatarPNG(t, 257, 257)} {
		_, err := decodeAvatar(bad)
		require.ErrorIs(t, err, room.ErrInvalidInput)
	}
}

func TestRoomAvatarBelongsToSeat(t *testing.T) {
	s, _ := newTestServer(t, testConfig(t, true, false))
	m := s.roomManager
	router := s.buildWebRouter()
	host, _ := m.GetOrCreateSession("")
	guest, _ := m.GetOrCreateSession("")
	r, err := m.CreateRoom(host, room.CreateParams{UserName: "主催", AgentCount: 5})
	require.NoError(t, err)
	_, err = m.Join(r, guest, "友達", "spectate", "", "", "")
	require.NoError(t, err)
	request := func(method, path string, sess *room.Session, body object, status int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.Token})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, status, w.Code)
		return w
	}
	target := "/api/v1/rooms/" + r.ID + "/avatar"
	body := object{"photo": avatarPNG(t, 192, 192), "expression": "smile"}
	request("PUT", target, guest, body, 403)
	request("PUT", target, host, object{"expression": "unknown"}, 400)
	request("PUT", target, host, object{"photo": strings.Repeat("A", maxWebBodySize)}, 413)
	_, err = m.Join(r, guest, "友達", "participate", "", "", "")
	require.NoError(t, err)
	url := func() string {
		for _, seat := range r.Project(nil)["seats"].([]map[string]any) {
			if seat["user_name"] == "友達" {
				require.Equal(t, "smile", seat["expression"])
				return seat["avatar_url"].(string)
			}
		}
		t.Fatal("画像がありません")
		return ""
	}
	request("PUT", target, guest, body, 200)
	first := url()
	out := request("GET", first, host, nil, 200)
	require.Contains(t, out.Header().Get("Cache-Control"), "no-store")
	require.Equal(t, "image/jpeg", out.Header().Get("Content-Type"))
	require.NotContains(t, out.Body.String(), "元画像の付加情報")
	pic, err := jpeg.Decode(out.Body)
	require.NoError(t, err)
	require.Equal(t, 192, pic.Bounds().Dx())
	request("PUT", target, guest, body, 200)
	require.NotEqual(t, first, url())
	request("GET", first, host, nil, 404)
	last := url()
	request("PUT", target, guest, object{"photo": ""}, 200)
	request("GET", last, host, nil, 404)
	request("PUT", target, guest, body, 200)
	last = url()
	require.NoError(t, m.Leave(r, guest))
	request("GET", last, host, nil, 404)
	for _, seat := range r.Project(nil)["seats"].([]map[string]any) {
		require.NotContains(t, seat, "avatar_url")
		require.NotContains(t, seat, "expression")
	}
}
