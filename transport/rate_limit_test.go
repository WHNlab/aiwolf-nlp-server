package transport

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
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

func TestTrustedCloudflaredSeparatesRateLimits(t *testing.T) {
	cfg := testConfig(t, true, false)
	cfg.Server.Web.PublicURL = "https://game.example"
	t.Setenv("AIWOLF_CLOUDFLARED_IPS", "172.18.0.1, ::1")
	s, err := NewServer(cfg)
	require.NoError(t, err)
	defer s.roomManager.BeginShutdown()
	defer s.rentalManager.Close()
	router := gin.New()
	router.GET("/", newIPRateLimiter(1, time.Minute).middleware(s, "回数制限"), func(c *gin.Context) {
		c.String(200, s.rateLimitIP(c))
	})
	request := func(peer, host string, headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "https://"+host+"/", nil)
		req.RemoteAddr = net.JoinHostPort(peer, "443")
		req.Header.Set("X-Forwarded-For", "192.0.2.100")
		for _, v := range headers {
			req.Header.Add("CF-Connecting-IP", v)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	const host = "game.example"
	const proxy = "172.18.0.1"
	require.Equal(t, "203.0.113.1", request(proxy, host, "203.0.113.1").Body.String())
	require.Equal(t, "203.0.113.2", request(proxy, host, "203.0.113.2").Body.String())
	require.Equal(t, 429, request("::1", host, "::ffff:203.0.113.1").Code)
	require.Equal(t, "2001:db8::1", request("::1", host, "2001:db8:0:0::1").Body.String())
	require.Equal(t, 429, request(proxy, host, "2001:db8::1").Code)
	require.Equal(t, proxy, request(proxy, host).Body.String())
	for _, headers := range [][]string{{"不正"}, {"203.0.113.3, 203.0.113.4"}, {"203.0.113.3", "203.0.113.4"}, {"127.0.0.1"}} {
		require.Equal(t, 429, request(proxy, host, headers...).Code)
	}
	require.Equal(t, 429, request(proxy, "other.example", "203.0.113.3").Code)
	require.Equal(t, "192.0.2.4", request("192.0.2.4", host, "203.0.113.3").Body.String())
	require.Equal(t, 429, request("192.0.2.4", host, "203.0.113.4").Code)
	s.cloudflareLimits = nil
	require.Equal(t, 429, request(proxy, host, "203.0.113.4").Code)
}

func TestCloudflaredLimitsRequireExplicitPeersAndHTTPS(t *testing.T) {
	limits, err := newCloudflareLimits("", "")
	require.NoError(t, err)
	require.Nil(t, limits)
	for _, ip := range []string{"*", "0.0.0.0", "10.0.0.0/8", "127.0.0.1,", "地名", "::", "fe80::1%en0"} {
		_, err := newCloudflareLimits(ip, "https://game.example")
		require.Error(t, err, ip)
	}
	for _, origin := range []string{"", "http://game.example"} {
		_, err := newCloudflareLimits("127.0.0.1", origin)
		require.Error(t, err)
	}
}
