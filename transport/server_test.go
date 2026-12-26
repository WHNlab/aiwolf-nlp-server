package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func testConfig(t *testing.T, web, auth bool) model.Config {
	t.Helper()
	cfg, err := model.LoadFromPath("../test/config/room.yml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("AIWOLF_REPLAY_DIR", filepath.Join(dir, "replays"))
	t.Setenv("AIWOLF_DATA_DIR", dir)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("SECRET_KEY", testSecret)
	cfg.Server.Web.Enable = web
	cfg.Server.Authentication.Enable = auth
	cfg.Matching.IsOptimize = false
	cfg.JSONLogger.OutputDir = filepath.Join(dir, "json")
	cfg.GameLogger.OutputDir = filepath.Join(dir, "game")
	cfg.RealtimeBroadcaster.OutputDir = filepath.Join(dir, "realtime")
	return *cfg
}

func newTestServer(t *testing.T, cfg model.Config) (*Server, string) {
	t.Helper()
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.buildRouter())
	t.Cleanup(ts.Close)
	return s, "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
}

func playerToken(t *testing.T, key, team string) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"role": "PLAYER", "team": team}).SignedString([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func dial(t *testing.T, url string, header http.Header) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		t.Fatalf("接続に失敗しました: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func readName(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatalf("NAMEを受信できません: %v", err)
	}
}

// expectClosed はサーバ側から切断されることを確かめる。
func expectClosed(t *testing.T, conn *websocket.Conn) error {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err := conn.ReadMessage()
	var netErr net.Error
	if err == nil || errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("切断されませんでした: %v", err)
	}
	return err
}

func expectRejected(t *testing.T, url string, header http.Header) {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(url, header)
	if err == nil {
		conn.Close()
		t.Fatalf("Upgradeが拒否されませんでした: %s", url)
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("401ではありません: %v", err)
	}
}

func expectPong(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	pong := make(chan struct{}, 1)
	conn.SetPongHandler(func(string) error {
		pong <- struct{}{}
		return nil
	})
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	go conn.ReadMessage()
	if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pong:
	case <-time.After(3 * time.Second):
		t.Fatal("接続が維持されていません")
	}
}

func waitConnected(t *testing.T, r *room.Room, sess *room.Session, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := json.Marshal(r.Project(sess))
		if err != nil {
			t.Fatal(err)
		}
		var view struct{ Connected int }
		if err := json.Unmarshal(data, &view); err != nil {
			t.Fatal(err)
		}
		if view.Connected == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("接続数が%dになりません: %d", want, view.Connected)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TTSの起動goroutineがディレクトリを作るため、削除失敗を無視できる一時ディレクトリを使う。
func segmentDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tts-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// ---- #31 ----

func TestAuthRequiresSecretKey(t *testing.T) {
	cfg := testConfig(t, false, true)
	for _, key := range []string{"", "short", testSecret[:31]} {
		t.Setenv("SECRET_KEY", key)
		if _, err := NewServer(cfg); err == nil {
			t.Errorf("%dバイトの鍵で起動しました", len(key))
		}
	}
	t.Setenv("SECRET_KEY", testSecret)
	if _, err := NewServer(cfg); err != nil {
		t.Fatal(err)
	}
}

// ---- #30 ----

func TestRawFilesHiddenWhenWebEnabled(t *testing.T) {
	cfg := testConfig(t, true, false)
	cfg.TTSBroadcaster.Enable = true
	cfg.TTSBroadcaster.SegmentDir = segmentDir(t)
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range s.buildRouter().Routes() {
		if strings.HasPrefix(route.Path, "/realtime") || strings.HasPrefix(route.Path, "/tts") {
			t.Errorf("Web有効時に生データが公開されています: %s", route.Path)
		}
	}
}

func TestRawFilesRequireReceiverToken(t *testing.T) {
	cfg := testConfig(t, false, true)
	cfg.TTSBroadcaster.Enable = true
	cfg.TTSBroadcaster.SegmentDir = segmentDir(t)
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	router := s.buildRouter()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"role": "RECEIVER"}).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/realtime/games.json", "/tts/x/playlist.m3u8"} {
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodGet, path, nil))
		if out.Code != http.StatusUnauthorized {
			t.Errorf("%s が無認証で%dを返しました", path, out.Code)
		}
		out = httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodGet, path+"?token="+token, nil))
		if out.Code == http.StatusUnauthorized {
			t.Errorf("%s がRECEIVERトークンを拒否しました", path)
		}
	}
}

// ---- #32 ----

func TestNameTimeout(t *testing.T) {
	s, url := newTestServer(t, testConfig(t, false, false))
	s.nameTimeout = 300 * time.Millisecond
	conn := dial(t, url, nil)
	readName(t, conn)
	expectClosed(t, conn)
}

func TestMessageSizeLimit(t *testing.T) {
	_, url := newTestServer(t, testConfig(t, false, false))
	conn := dial(t, url, nil)
	readName(t, conn)
	if err := conn.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("a", maxMessageSize+1))); err != nil {
		t.Fatal(err)
	}
	if err := expectClosed(t, conn); !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		t.Fatalf("サイズ超過として切断されていません: %v", err)
	}
}

func TestNameDeadlineReleased(t *testing.T) {
	s, url := newTestServer(t, testConfig(t, false, false))
	s.nameTimeout = 300 * time.Millisecond
	conn := dial(t, url, nil)
	readName(t, conn)
	if err := conn.WriteMessage(websocket.TextMessage, []byte("waiting1")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * s.nameTimeout)
	expectPong(t, conn)
}

// 他のテストの接続には影響を与えず、このサーバのPong期限だけ短縮する。
type shortPongListener struct{ net.Listener }
type shortPongConn struct{ net.Conn }

func (l shortPongListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return shortPongConn{c}, nil
}

func (c shortPongConn) SetReadDeadline(deadline time.Time) error {
	if time.Until(deadline) > model.PongTimeout/2 {
		deadline = time.Now().Add(300 * time.Millisecond)
	}
	return c.Conn.SetReadDeadline(deadline)
}

func TestRoomDropsSilentAgentAfterName(t *testing.T) {
	s, err := NewServer(testConfig(t, true, false))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(s.buildRouter())
	ts.Listener = shortPongListener{ts.Listener}
	ts.Start()
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	host, _ := s.roomManager.GetOrCreateSession("")
	r, err := s.roomManager.CreateRoom(host, room.CreateParams{UserName: "主", AgentCount: 5})
	if err != nil {
		t.Fatal(err)
	}
	client := dial(t, r.InviteFor(host, url, "http://localhost")["ws_url"].(string), nil)
	readName(t, client)
	if err := client.WriteMessage(websocket.TextMessage, []byte("Muse")); err != nil {
		t.Fatal(err)
	}
	waitConnected(t, r, host, 1)
	// NAMEの直後に応答が途絶えた席を、接続済みの人数に含め続けない。
	waitConnected(t, r, host, 0)
	client.SetPingHandler(func(string) error { return nil })
	expectClosed(t, client)
	if r.Project(host)["participants"] != 1 {
		t.Fatal("切断したAIの持ち主まで退室しました")
	}
}

func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(":0", http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 || srv.IdleTimeout <= 0 || srv.WriteTimeout != 0 {
		t.Fatalf("タイムアウト設定が不正です: %+v", srv)
	}
}

func TestPlayerTokenCheckedBeforeUpgrade(t *testing.T) {
	_, url := newTestServer(t, testConfig(t, false, true))
	expectRejected(t, url, nil)
	expectRejected(t, url+"?token="+playerToken(t, "wrong-key-wrong-key-wrong-key-wrong", "a"), nil)
	// Web無効時は room_id を付けても待機部屋の経路なので、JWTを省けない。
	expectRejected(t, url+"?room_id=x&seat_token=y", nil)

	ok := dial(t, url, http.Header{"Authorization": {"Bearer " + playerToken(t, testSecret, "team")}})
	readName(t, ok)
	ok.WriteMessage(websocket.TextMessage, []byte("team1"))
	expectPong(t, ok)

	other := dial(t, url+"?token="+playerToken(t, testSecret, "team"), nil)
	readName(t, other)
	other.WriteMessage(websocket.TextMessage, []byte("another1"))
	expectClosed(t, other)
}

// ---- #33 ----

type captureRentalDriver struct{ seat *room.Seat }

func (d *captureRentalDriver) Available() (bool, string) { return true, "" }
func (d *captureRentalDriver) Attach(_ *room.Room, seat *room.Seat, _, _ string, _ func(string, string)) error {
	d.seat = seat
	return nil
}
func (d *captureRentalDriver) Detach(*room.Seat) {}

func TestRoomConnectionWithAuthentication(t *testing.T) {
	cfg := testConfig(t, true, true)
	s, url := newTestServer(t, cfg)
	// 登録済みのドライバは別の型に差し替えられないため、ルーム管理ごと作り直す。
	s.roomManager = room.NewManager(cfg, s.newObserver)
	driver := &captureRentalDriver{}
	s.roomManager.SetRentalDriver(driver)
	sess, _ := s.roomManager.GetOrCreateSession("")
	r, err := s.roomManager.CreateRoom(sess, room.CreateParams{UserName: "所有者", AgentCount: 5, AgentSource: "rental"})
	if err != nil {
		t.Fatal(err)
	}
	guest, _ := s.roomManager.GetOrCreateSession("")
	if _, err := s.roomManager.Join(r, guest, "友達", "participate", "", "", ""); err != nil {
		t.Fatal(err)
	}
	invite := r.InviteFor(guest, url, "http://localhost")["ws_url"].(string)
	rentalURL := url + "?room_id=" + r.ID + "&seat_token=" + driver.seat.Token

	expectRejected(t, url+"?room_id="+r.ID, nil)
	expectRejected(t, url+"?room_id="+r.ID+"&seat_token=wrong", nil)
	expectRejected(t, strings.Replace(invite, r.ID, "unknown", 1), nil)
	expectRejected(t, rentalURL, nil)

	external := dial(t, invite, nil)
	readName(t, external)
	external.WriteMessage(websocket.TextMessage, []byte("friend"))
	waitConnected(t, r, sess, 1)

	internal := dial(t, rentalURL, http.Header{"X-Rental-Token": {driver.seat.InternalToken}})
	readName(t, internal)
	internal.WriteMessage(websocket.TextMessage, []byte("rental"))
	waitConnected(t, r, sess, 2)
}

// ---- #25 ----

func TestLateNameDuringShutdownIsClosed(t *testing.T) {
	s, url := newTestServer(t, testConfig(t, false, false))
	conn := dial(t, url, nil)
	readName(t, conn)
	s.manager.BeginShutdown()
	conn.WriteMessage(websocket.TextMessage, []byte("late1"))
	expectClosed(t, conn)
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// playAgent は release が閉じるまで最初の発言を保留し、ゲームを進行中に保つ。
func playAgent(conn *websocket.Conn, name string, talking func(), release <-chan struct{}) {
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var packet struct{ Request string }
		if json.Unmarshal(msg, &packet) != nil {
			continue
		}
		var reply string
		switch packet.Request {
		case "NAME":
			reply = name
		case "TALK", "WHISPER":
			talking()
			<-release
			reply = "Over"
		case "VOTE", "DIVINE", "GUARD", "ATTACK":
			reply = "Agent[01]"
		default:
			continue
		}
		conn.WriteMessage(websocket.TextMessage, []byte(reply))
	}
}

func TestShutdownWaitsForGames(t *testing.T) {
	cfg := testConfig(t, true, false)
	cfg.Server.WebSocket.Port = freePort(t)
	cfg.Server.Web.Port = freePort(t)
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	replayDir := os.Getenv("AIWOLF_REPLAY_DIR")
	var replaysAtClose int
	s.closeRental = func() {
		files, _ := filepath.Glob(filepath.Join(replayDir, "*.json"))
		replaysAtClose = len(files)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan struct{})
	go func() {
		defer close(served)
		s.RunContext(ctx)
	}()
	webURL := "http://127.0.0.1:" + strconv.Itoa(cfg.Server.Web.Port)
	wsURL := "ws://127.0.0.1:" + strconv.Itoa(cfg.Server.WebSocket.Port) + "/ws"
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if res, err := http.Get(webURL + "/api/v1/healthz"); err == nil {
			res.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("サーバが起動しません")
		}
	}

	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()
	roomTalking, waitingTalking := make(chan struct{}), make(chan struct{})
	roomTalk := sync.OnceFunc(func() { close(roomTalking) })
	waitingTalk := sync.OnceFunc(func() { close(waitingTalking) })

	host, _ := s.roomManager.GetOrCreateSession("")
	r, err := s.roomManager.CreateRoom(host, room.CreateParams{UserName: "ホスト", AgentCount: 5})
	if err != nil {
		t.Fatal(err)
	}
	sessions := []*room.Session{host}
	for i := 1; i < 5; i++ {
		sess, _ := s.roomManager.GetOrCreateSession("")
		if _, err := s.roomManager.Join(r, sess, "参加"+strconv.Itoa(i), "participate", "", "", ""); err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, sess)
	}
	for i, sess := range sessions {
		go playAgent(dial(t, r.InviteFor(sess, wsURL, "http://localhost")["ws_url"].(string), nil), "r"+strconv.Itoa(i), roomTalk, release)
	}
	waitConnected(t, r, host, 5)
	if err := s.roomManager.Start(r, host); err != nil {
		t.Fatal(err)
	}
	for _, team := range []string{"wa", "wb", "wc", "wd", "we"} {
		go playAgent(dial(t, wsURL, nil), team, waitingTalk, release)
	}
	otherHost, _ := s.roomManager.GetOrCreateSession("")
	other, err := s.roomManager.CreateRoom(otherHost, room.CreateParams{UserName: "別室", AgentCount: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []chan struct{}{roomTalking, waitingTalking} {
		select {
		case <-ch:
		case <-time.After(30 * time.Second):
			t.Fatal("ゲームが始まりません")
		}
	}

	cancel()
	for deadline := time.Now().Add(5 * time.Second); !s.manager.IsShuttingDown(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("停止処理が始まりません")
		}
	}
	time.Sleep(200 * time.Millisecond)
	for _, path := range []string{"/api/v1/rooms", "/api/v1/rooms/" + other.ID + "/join", "/api/v1/rooms/" + other.ID + "/start", "/api/v1/rooms/" + other.ID + "/rental"} {
		method := http.MethodPost
		if strings.HasSuffix(path, "/rental") {
			method = http.MethodPut
		}
		req, err := http.NewRequest(method, webURL+path, strings.NewReader(`{"user_name":"遅刻","name":"遅刻","agent_count":5,"mode":"participate"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: otherHost.Token})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("停止準備中の %s が%dを返しました", path, res.StatusCode)
		}
	}
	select {
	case <-served:
		t.Fatal("ゲームの終了を待たずに停止しました")
	default:
	}

	releaseOnce()
	select {
	case <-served:
	case <-time.After(2 * time.Minute):
		t.Fatal("停止が完了しません")
	}
	if replaysAtClose != 1 {
		t.Fatalf("レンタル停止の時点で対戦記録が保存されていません: %d", replaysAtClose)
	}
	if n := s.manager.ActiveCount(); n != 0 {
		t.Fatalf("待機部屋のゲームが残っています: %d", n)
	}
}
