package transport

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/rental"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/gorilla/websocket"
)

func TestErrorResponses(t *testing.T) {
	for err, want := range map[error]int{
		rental.ErrNoWorkers:   http.StatusServiceUnavailable,
		rental.ErrUnavailable: http.StatusServiceUnavailable,
		fmt.Errorf("開始できません: %w", room.ErrNotReady): http.StatusConflict,
		room.ErrRentalInUse:  http.StatusConflict,
		room.ErrInvalidInput: http.StatusBadRequest,
	} {
		if got := errorStatus(err); got != want {
			t.Errorf("%vのステータスが%dです", err, got)
		}
	}

	s, err := NewServer(testConfig(t, true, true))
	if err != nil {
		t.Fatal(err)
	}
	web := s.buildWebRouter()
	rec := httptest.NewRecorder()
	web.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/missing.js", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Errorf("404の応答が不正です: %d %q", rec.Code, rec.Body)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms", strings.NewReader(`{"user_name":"主催者","agent_count":5,"mode":"participate"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	web.ServeHTTP(rec, req)
	if n := len(rec.Result().Cookies()); rec.Code != http.StatusOK || n != 1 {
		t.Errorf("Cookieの発行が不正です: %d cookies=%d", rec.Code, n)
	}

	cfg := testConfig(t, false, true)
	s, err = NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.buildRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/games", nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Errorf("401の応答が不正です: %d %q", rec.Code, rec.Body)
	}
}

func TestRoomEventsFlushImmediately(t *testing.T) {
	s, err := NewServer(testConfig(t, true, false))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.buildWebRouter())
	// 後に登録した方が先に動くため、SSEの接続を切ってから閉じる。
	t.Cleanup(ts.Close)
	host, _ := s.roomManager.GetOrCreateSession("")
	r, err := s.roomManager.CreateRoom(host, room.CreateParams{UserName: "主催者", AgentCount: 5, Mode: "participate"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/rooms/"+r.ID+"/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("初回応答がありません: %v", err)
	}
	defer res.Body.Close()
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil && err != io.EOF || line != ": connected\n" {
		t.Fatalf("初回の行が不正です: %q %v", line, err)
	}
}

func TestRejectedPlayerReceivesReason(t *testing.T) {
	_, url := newTestServer(t, testConfig(t, false, true))
	conn := dial(t, url+"?token="+playerToken(t, testSecret, "correct"), nil)
	readName(t, conn)
	conn.WriteMessage(websocket.TextMessage, []byte("other"))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("拒否理由が届きません: %v", err)
	}
}

func TestShutdownRejectionReceivesReason(t *testing.T) {
	s, url := newTestServer(t, testConfig(t, false, false))
	conn := dial(t, url, nil)
	readName(t, conn)
	s.manager.BeginShutdown()
	conn.WriteMessage(websocket.TextMessage, []byte("late"))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseServiceRestart) {
		t.Fatalf("停止の理由が届きません: %v", err)
	}
}
