package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
)

func TestCreateRoomRateLimitIgnoresForwardedFor(t *testing.T) {
	cfg, err := model.LoadFromPath("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{config: *cfg, roomManager: room.NewManager(*cfg, nil)}
	router := s.buildWebRouter()
	create := func(remote, forwarded string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms", strings.NewReader(`{"user_name":"主催者","agent_count":5}`))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", forwarded)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out.Code
	}
	for i := range createRoomLimit {
		if code := create("192.0.2.1:1000", fmt.Sprintf("10.0.0.%d", i)); code != http.StatusOK {
			t.Fatalf("上限内の作成が拒否されました: %d", code)
		}
	}
	if code := create("192.0.2.1:2000", "10.9.9.9"); code != http.StatusTooManyRequests {
		t.Fatalf("作成が制限されていません: %d", code)
	}
	if code := create("192.0.2.2:1000", ""); code != http.StatusOK {
		t.Fatalf("別のIPが拒否されました: %d", code)
	}
}

func TestRateLimiterResetsAfterWindow(t *testing.T) {
	now := time.Now()
	l := newIPRateLimiter(1, time.Minute)
	l.now = func() time.Time { return now }
	if !l.allow("a") || l.allow("a") {
		t.Fatal("上限が適用されていません")
	}
	now = now.Add(time.Minute)
	if !l.allow("a") {
		t.Fatal("期間経過後に解除されません")
	}
}
