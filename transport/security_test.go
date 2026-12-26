package transport

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func serveWeb(s *Server, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://game.local:8080"+path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	out := httptest.NewRecorder()
	s.buildWebRouter().ServeHTTP(out, req)
	return out
}

const createBody = `{"user_name":"所有者","agent_count":5}`

func TestCreateRoomRejectsCrossSite(t *testing.T) {
	s, _ := newTestServer(t, testConfig(t, true, false))
	for _, tc := range []struct {
		name, origin, contentType string
		want                      int
	}{
		{"別オリジン", "https://evil.example", "application/json", http.StatusForbidden},
		{"nullオリジン", "null", "application/json", http.StatusForbidden},
		{"フォーム送信", "", "text/plain", http.StatusUnsupportedMediaType},
		{"Content-Typeなし", "", "", http.StatusUnsupportedMediaType},
		{"同一オリジン", "http://game.local:8080", "application/json; charset=utf-8", http.StatusOK},
	} {
		out := serveWeb(s, "POST", "/api/v1/rooms", createBody, map[string]string{"Origin": tc.origin, "Content-Type": tc.contentType})
		if out.Code != tc.want {
			t.Errorf("%s: %d %s", tc.name, out.Code, out.Body)
		}
		if tc.want != http.StatusOK && out.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: 拒否した要求にCookieを発行しました", tc.name)
		}
	}
	// ボディなしの更新APIは Content-Type を要求しない。
	if out := serveWeb(s, "POST", "/api/v1/rooms/none/leave", "", nil); out.Code != http.StatusNotFound {
		t.Errorf("ボディなしの呼び出し: %d %s", out.Code, out.Body)
	}
}

func TestWebSocketOrigin(t *testing.T) {
	cfg := testConfig(t, false, false)
	cfg.Server.AllowedOrigins = []string{"https://viewer.example/"}
	_, wsURL := newTestServer(t, cfg)
	host := strings.TrimSuffix(strings.TrimPrefix(wsURL, "ws://"), "/ws")
	for _, tc := range []struct {
		origin string
		ok     bool
	}{
		{"", true},
		{"http://" + host, true},
		{"https://viewer.example", true},
		{"http://viewer.example", false},
		{"https://viewer.example.evil.example", false},
		{"http://127.0.0.1:1", false},
		{"null", false},
	} {
		header := http.Header{}
		if tc.origin != "" {
			header.Set("Origin", tc.origin)
		}
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
		if tc.ok {
			if err != nil {
				t.Errorf("%q: 接続できません: %v", tc.origin, err)
				continue
			}
			conn.Close()
		} else if err == nil {
			conn.Close()
			t.Errorf("%q: 拒否されませんでした", tc.origin)
		} else if resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Errorf("%q: 403ではありません: %v", tc.origin, err)
		}
	}
}

func TestCORSOnlyForListedOrigins(t *testing.T) {
	cfg := testConfig(t, true, false)
	cfg.Server.AllowedOrigins = []string{"https://viewer.example"}
	s, _ := newTestServer(t, cfg)
	for name, router := range map[string]http.Handler{"ws": s.buildRouter(), "web": s.buildWebRouter()} {
		for origin, want := range map[string]string{"https://viewer.example": "https://viewer.example", "https://evil.example": ""} {
			for _, method := range []string{"GET", "OPTIONS"} {
				req := httptest.NewRequest(method, "/api/v1/healthz", nil)
				req.Header.Set("Origin", origin)
				out := httptest.NewRecorder()
				router.ServeHTTP(out, req)
				if got := out.Header().Get("Access-Control-Allow-Origin"); got != want {
					t.Errorf("%s %s %s: Allow-Origin=%q", name, method, origin, got)
				}
				if out.Header().Get("Access-Control-Allow-Credentials") != "" || out.Header().Get("Vary") != "Origin" {
					t.Errorf("%s %s %s: ヘッダが不正です: %v", name, method, origin, out.Header())
				}
				if method == "OPTIONS" && out.Code != http.StatusNoContent {
					t.Errorf("%s: プリフライトが%dです", name, out.Code)
				}
			}
		}
	}
	for _, bad := range []string{"*", "viewer.example", "https://viewer.example/path", "https://*.example"} {
		cfg.Server.AllowedOrigins = []string{bad}
		if _, err := NewServer(cfg); err == nil {
			t.Errorf("不正な許可リストを受け付けました: %q", bad)
		}
	}
}

func TestWebBodyLimit(t *testing.T) {
	s, _ := newTestServer(t, testConfig(t, true, false))
	ts := httptest.NewServer(s.buildWebRouter())
	defer ts.Close()
	huge := `{"user_name":"` + strings.Repeat("a", maxWebBodySize) + `"}`
	for _, route := range s.buildWebRouter().Routes() {
		if route.Method != http.MethodPost && route.Method != http.MethodPut {
			continue
		}
		path := strings.NewReplacer(":id", "none", ":seat_id", "none").Replace(route.Path)
		for _, chunked := range []bool{false, true} {
			var body io.Reader = strings.NewReader(huge)
			if chunked {
				// 長さを隠すと Content-Length なしの chunked で送られる。
				body = io.MultiReader(body)
			}
			req, err := http.NewRequest(route.Method, ts.URL+path, body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusRequestEntityTooLarge {
				t.Errorf("%s %s chunked=%v: %d", route.Method, path, chunked, res.StatusCode)
			}
		}
	}
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/rooms", io.MultiReader(strings.NewReader(createBody)))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("上限内のchunked: %d", res.StatusCode)
	}
}

func TestSessionCookieSecure(t *testing.T) {
	for _, secure := range []bool{false, true} {
		cfg := testConfig(t, true, false)
		cfg.Server.Web.SecureCookie = secure
		s, _ := newTestServer(t, cfg)
		out := serveWeb(s, "POST", "/api/v1/rooms", createBody, map[string]string{"Content-Type": "application/json", "X-Forwarded-Proto": "https"})
		cookies := out.Result().Cookies()
		if len(cookies) == 0 || cookies[0].Secure != secure {
			t.Errorf("secure_cookie=%v: %v", secure, cookies)
		}
	}
}

func TestLogsOmitTokens(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	s, _ := newTestServer(t, testConfig(t, false, false))
	router := s.buildRouter()
	router.GET("/panic", func(*gin.Context) { panic("テスト") })
	router.GET("/broken", func(*gin.Context) { panic(&net.OpError{Op: "write", Err: os.NewSyscallError("write", syscall.EPIPE)}) })
	for _, path := range []string{"/api/v1/healthz", "/panic", "/broken", "/ws"} {
		req := httptest.NewRequest("GET", path+"?token=SECRET-A&seat_token=SECRET-B", nil)
		req.Header.Set("Cookie", sessionCookieName+"=SECRET-C")
		router.ServeHTTP(httptest.NewRecorder(), req)
	}
	logs := buf.String()
	if strings.Contains(logs, "SECRET-") {
		t.Errorf("トークンがログに出ています: %s", logs)
	}
	for _, want := range []string{"path=/api/v1/healthz", "panicが発生しました", "接続が切れました"} {
		if !strings.Contains(logs, want) {
			t.Errorf("ログに%qがありません", want)
		}
	}
}

func TestServeFailsWhenPortInUse(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	cfg := testConfig(t, true, false)
	cfg.Server.WebSocket.Port = freePort(t)
	cfg.Server.Web.Port = busy.Addr().(*net.TCPAddr).Port
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.RunContext(ctx); err == nil {
		t.Fatal("待受に失敗してもエラーになりません")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(cfg.Server.WebSocket.Port))
	if err != nil {
		t.Fatalf("成功した側の待受が閉じられていません: %v", err)
	}
	ln.Close()
}

func TestServeDrainsWhenListenerFails(t *testing.T) {
	cfg := testConfig(t, true, false)
	cfg.Server.WebSocket.Port = freePort(t)
	cfg.Server.Web.Port = freePort(t)
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	drained := false
	closeRental := s.closeRental
	s.closeRental = func() { drained = true; closeRental() }
	servers, listeners, err := s.listen()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.serveListeners(context.Background(), servers, listeners) }()
	listeners[1].Close()
	select {
	case err := <-done:
		if err == nil || !drained || !s.manager.IsShuttingDown() {
			t.Fatalf("停止手順が不正です: err=%v drained=%v", err, drained)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("停止しません")
	}
}

func TestSecureSessionAtHTTPSOrigin(t *testing.T) {
	cfg := testConfig(t, true, false)
	cfg.Server.Web.PublicURL = "https://game.example.org"
	cfg.Server.Web.SecureCookie = false
	s, _ := newTestServer(t, cfg)
	out := serveWeb(s, "POST", "/api/v1/rooms", createBody, map[string]string{"Content-Type": "application/json"})
	cookies := out.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("HTTPS公開時に保護されたCookieが発行されません")
	}
	if !strings.Contains(out.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("個別のルーム情報をキャッシュできます")
	}
}
