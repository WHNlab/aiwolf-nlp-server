package transport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/stretchr/testify/require"
)

func TestProfileAccessAndRestart(t *testing.T) {
	cfg := testConfig(t, true, false)
	s, err := NewServer(cfg)
	require.NoError(t, err)
	router := s.buildWebRouter()
	defer s.agents.Close()
	request := func(path string, body object, device, bearer string, want int) (object, string) {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		method := "POST"
		if body == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "https://game.local"+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if device != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: device})
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, "%s %s %s", method, path, rec.Body)
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		var out object
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		cookies := rec.Result().Cookies()
		if len(cookies) > 0 {
			require.Len(t, cookies, 1)
			require.True(t, cookies[0].Secure)
			require.True(t, cookies[0].HttpOnly)
			require.Positive(t, cookies[0].MaxAge)
			device = cookies[0].Value
		}
		return out, device
	}
	const profile = "/api/v1/profile"
	empty, _ := request(profile, nil, "", "", 200)
	require.Nil(t, empty["win_rate"])
	key, device := request(profile+"/stats-key", object{"enabled": true}, "", "", 200)
	reader := key["stats_key"].(string)
	require.NotEmpty(t, device)
	code, _ := request(profile+"/recovery", object{}, device, "", 200)
	restore := object{"code": code["recovery_code"]}
	require.NoError(t, s.roomManager.Players.Record(store.Device(device), true, false))
	owner := s.roomManager.Session(device)
	r, err := s.roomManager.CreateRoom(owner, room.CreateParams{UserName: "本人", AgentCount: 5})
	require.NoError(t, err)
	request(profile+"/restore", restore, device, "", 409)
	request(profile+"/restore", object{"code": reader}, "", "", 401)
	read, other := request(profile+"/restore", restore, "", "", 200)
	require.NotEqual(t, device, other)
	require.NotEqual(t, code["recovery_code"], read["recovery_code"])
	request(profile+"/restore", restore, "", "", 401)
	otherSession := s.roomManager.Session(other)
	_, _, waiting := r.AgentSeat(otherSession)
	require.False(t, waiting)
	_, err = s.roomManager.Join(r, otherSession, "別端末", "participate", "", "", "")
	require.ErrorIs(t, err, room.ErrDuplicatePlayer)
	request("/agent/v1/stats", nil, "", device, 401)
	request("/agent/v1/stats", nil, "", code["recovery_code"].(string), 401)
	request("/agent/v1/state", nil, "", reader, 401)
	out, _ := request("/agent/v1/stats", nil, "", reader, 200)
	stats := out["stats"].(object)
	require.Equal(t, float64(100), stats["win_rate"])
	require.Len(t, stats, 5)
	require.NoError(t, s.roomManager.Close(r, owner))
	s.roomManager.BeginShutdown()
	second, err := NewServer(cfg)
	require.NoError(t, err)
	router = second.buildWebRouter()
	defer second.agents.Close()
	for _, cookie := range []string{device, other} {
		view, current := request(profile, nil, cookie, "", 200)
		require.Equal(t, cookie, current)
		require.Equal(t, float64(1), view["games"])
		require.Equal(t, true, view["has_recovery"])
		require.NotContains(t, view, "stats_key")
		require.NotContains(t, view, "recovery_code")
	}
	request(profile+"/stats-key", object{"enabled": false}, other, "", 200)
	request("/agent/v1/stats", nil, "", reader, 401)
	request(profile+"/stats-key", object{}, device, "", 400)
	wrong, _ := request(profile, nil, reader, "", 200)
	require.Zero(t, wrong["games"])
}

func TestProfileSameOrigin(t *testing.T) {
	s, _ := newTestServer(t, testConfig(t, true, false))
	for _, suffix := range []string{"recovery", "restore", "stats-key"} {
		rec := serveWeb(s, "POST", "/api/v1/profile/"+suffix, "{}", map[string]string{"Origin": "https://elsewhere.example", "Content-Type": "application/json"})
		require.Equal(t, 403, rec.Code)
		require.Empty(t, rec.Result().Cookies())
	}
}

func TestUnreadableProfilePreservesDevice(t *testing.T) {
	cfg := testConfig(t, true, false)
	dir := filepath.Join(os.Getenv("AIWOLF_DATA_DIR"), "players")
	players, err := store.NewPlayers(dir)
	require.NoError(t, err)
	token := store.NewDevice()
	require.NoError(t, players.Record(store.Device(token), true, false))
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	original, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files[0], []byte("{"), 0600))

	s, err := NewServer(cfg)
	require.NoError(t, err)
	router := s.buildWebRouter()
	defer s.agents.Close()
	defer s.roomManager.BeginShutdown()
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	for _, rec := range []*httptest.ResponseRecorder{
		send("GET", "/api/v1/profile", ""),
		send("POST", "/api/v1/profile/recovery", "{}"),
		send("POST", "/api/v1/profile/restore", `{"code":"test"}`),
		send("POST", "/api/v1/rooms", `{"user_name":"本人","agent_count":5}`),
	} {
		require.Equal(t, 503, rec.Code)
		require.Empty(t, rec.Result().Cookies())
	}
	require.Nil(t, s.roomManager.Session(token))
	require.NoError(t, os.WriteFile(files[0], original, 0600))
	retry := send("GET", "/api/v1/profile", "")
	require.Equal(t, 200, retry.Code)
	require.Contains(t, retry.Body.String(), `"wins":1`)
	require.Empty(t, retry.Result().Cookies())
	create := send("POST", "/api/v1/rooms", `{"user_name":"本人","agent_count":5}`)
	require.Equal(t, 200, create.Code)
	require.Equal(t, token, create.Result().Cookies()[0].Value)
}
