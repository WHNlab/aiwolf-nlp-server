package room

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/gorilla/websocket"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newClockedManager(t *testing.T) (*Manager, *batchRentalDriver, *fakeClock) {
	t.Helper()
	m, d := newBatchRentalManager(t)
	clock := &fakeClock{now: time.Now()}
	m.now = clock.Now
	return m, d, clock
}

func createRoom(t *testing.T, m *Manager, source string) (*Room, *Session) {
	t.Helper()
	sess, _ := m.GetOrCreateSession("")
	r, err := m.CreateRoom(sess, CreateParams{UserName: "主催者", AgentCount: 5, Mode: "participate", AgentSource: source})
	if err != nil {
		t.Fatal(err)
	}
	return r, sess
}

func status(r *Room) Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Status
}

// dialSeat は実際のWebSocketで席に接続し、クライアント側の接続を返す。
func dialSeat(t *testing.T, m *Manager, roomID, token string) (*websocket.Conn, error) {
	t.Helper()
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			result <- err
			return
		}
		header := r.Header.Clone()
		conn, err := model.NewRoomConnection(ws, &header)
		if err == nil {
			err = m.AgentJoin(roomID, token, conn)
		}
		if err != nil {
			ws.Close()
		}
		result <- err
	}))
	t.Cleanup(server.Close)
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if _, _, err := client.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if err := client.WriteMessage(websocket.TextMessage, []byte("テストAI")); err != nil {
		t.Fatal(err)
	}
	return client, <-result
}

func expectClosed(t *testing.T, client *websocket.Conn) {
	t.Helper()
	client.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err := client.ReadMessage()
	var timeout interface{ Timeout() bool }
	if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("接続が切断されていません: %v", err)
	}
}

func TestWaitingRentalRoomExpiresWithoutRequests(t *testing.T) {
	m, driver, clock := newClockedManager(t)
	m.sweepInterval = 5 * time.Millisecond
	r, _ := createRoom(t, m, "rental")
	ch, cancel, _ := m.Subscribe(r, nil)
	defer cancel()
	token := r.Seats[1].Token

	clock.Add(rentalWaitingTTL - time.Second)
	time.Sleep(30 * time.Millisecond)
	if status(r) != StatusWaiting {
		t.Fatal("期限前にルームが閉じられました")
	}
	clock.Add(time.Second)
	deadline := time.After(3 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-ch:
		case <-deadline:
			t.Fatal("期限切れで購読が終了しません")
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Status != StatusClosed || r.AbortMsg == "" || len(driver.seats) != 0 {
		t.Fatalf("期限切れの解放が不完全です: status=%s workers=%d", r.Status, len(driver.seats))
	}
	if _, ok := m.seatTokens.Load(token); ok {
		t.Fatal("招待トークンが残っています")
	}
}

func TestWaitingRoomExpiryDisconnectsAgentsAndBlocksStart(t *testing.T) {
	m, _, clock := newClockedManager(t)
	r, host := createRoom(t, m, "external")
	client, err := dialSeat(t, m, r.ID, r.Seats[0].Token)
	if err != nil {
		t.Fatal(err)
	}
	clock.Add(rentalWaitingTTL)
	m.pruneExpired()
	if status(r) != StatusWaiting {
		t.Fatal("レンタル席のないルームが短い期限で閉じられました")
	}
	clock.Add(waitingRoomTTL)
	// 定期処理より先に開始が届いても、期限切れのルームは開始させない。
	if err := m.Start(r, host); err != ErrRoomExpired {
		t.Fatalf("期限切れのルームを開始できました: %v", err)
	}
	expectClosed(t, client)
	if _, ok := m.seatConns.Load(r.Seats[0]); ok {
		t.Fatal("接続が残っています")
	}
	clock.Add(closedRoomRetention)
	if m.GetRoom(r.ID) != nil {
		t.Fatal("閉室したルームがメモリに残っています")
	}
}

func TestRentalReservationCannotBeExtendedByRejoining(t *testing.T) {
	m, _, clock := newClockedManager(t)
	r, _ := createRoom(t, m, "external")
	friend, _ := m.GetOrCreateSession("")
	if _, err := m.Join(r, friend, "友達", "participate", "rental", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Leave(r, friend); err != nil {
		t.Fatal(err)
	}
	clock.Add(rentalWaitingTTL)
	if _, err := m.Join(r, friend, "友達", "participate", "rental", "", ""); err != ErrRentalReservationExpired {
		t.Fatalf("予約を取り直して期限を延ばせました: %v", err)
	}
	if status(r) != StatusWaiting {
		t.Fatal("レンタル席を返したルームまで閉じられました")
	}
}

func TestActiveRoomLimitAndIdleSessionPruning(t *testing.T) {
	m, _, clock := newClockedManager(t)
	var host *Session
	for range maxActiveRooms {
		_, host = createRoom(t, m, "external")
	}
	sess, _ := m.GetOrCreateSession("")
	if _, err := m.CreateRoom(sess, CreateParams{UserName: "超過", AgentCount: 5}); err != ErrTooManyRooms {
		t.Fatalf("ルーム総数の上限がありません: %v", err)
	}
	clock.Add(sessionIdleTTL)
	m.pruneSessions()
	if m.Session(sess.Token) != nil || m.Session(host.Token) == nil {
		t.Fatal("未使用セッションだけを破棄できていません")
	}
}

func TestSubscriberLimit(t *testing.T) {
	m, _, _ := newClockedManager(t)
	r, _ := createRoom(t, m, "external")
	for range maxSubscribersPerRoom {
		_, cancel, ok := m.Subscribe(r, nil)
		if !ok {
			t.Fatal("上限内の購読が拒否されました")
		}
		defer cancel()
	}
	if _, _, ok := m.Subscribe(r, nil); ok {
		t.Fatal("購読数の上限がありません")
	}
}

func TestLeaveRevokesSeatCredentials(t *testing.T) {
	m, _, _ := newClockedManager(t)
	r, _ := createRoom(t, m, "external")
	first, _ := m.GetOrCreateSession("")
	member, err := m.Join(r, first, "退室者", "participate", "external", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	seat := r.seatByUser(first.UserID)
	token, phrase, inbox := seat.Token, seat.KeyPhrase, seat.Inbox
	r.mu.Unlock()
	client, err := dialSeat(t, m, r.ID, token)
	if err != nil || member.SeatID != seat.ID {
		t.Fatal(err)
	}
	if err := m.Leave(r, first); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, client)
	if seat.Token == token || seat.KeyPhrase == phrase || seat.Inbox == inbox || seat.Connected {
		t.Fatal("退室後も席の認証情報が残っています")
	}
	if _, err := dialSeat(t, m, r.ID, token); err != ErrInvalidToken {
		t.Fatalf("旧トークンで空席に接続できました: %v", err)
	}
	// 持ち主のいない席は、現行トークンを知られても接続させない。
	if _, err := dialSeat(t, m, r.ID, seat.Token); err != ErrInvalidToken {
		t.Fatalf("持ち主のいない席に接続できました: %v", err)
	}
	second, _ := m.GetOrCreateSession("")
	if _, err := m.Join(r, second, "次の人", "participate", "external", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := dialSeat(t, m, r.ID, token); err != ErrInvalidToken {
		t.Fatalf("旧トークンで次の利用者の席に接続できました: %v", err)
	}
	if _, err := dialSeat(t, m, r.ID, seat.Token); err != nil {
		t.Fatal(err)
	}
}

func TestAdviceRateAndTotalLimits(t *testing.T) {
	m, _, clock := newClockedManager(t)
	r, host := createRoom(t, m, "external")
	r.mu.Lock()
	r.Status = StatusRunning
	r.mu.Unlock()
	for range maxAdvicePerWin {
		if err := m.SendAdvice(r, host, "助言"); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.SendAdvice(r, host, "助言"); err != ErrAdviceRateLimited {
		t.Fatalf("送信頻度の制限がありません: %v", err)
	}
	for sent := maxAdvicePerWin; sent < maxAdvicePerGame; sent++ {
		if sent%maxAdvicePerWin == 0 {
			clock.Add(adviceWindow)
		}
		if err := m.SendAdvice(r, host, "助言"); err != nil {
			t.Fatal(err)
		}
	}
	clock.Add(adviceWindow)
	if err := m.SendAdvice(r, host, "助言"); err != ErrAdviceLimit {
		t.Fatalf("送信件数の上限がありません: %v", err)
	}
}

func TestWaitingDeadlineFollowsRentalSeats(t *testing.T) {
	m, _, clock := newClockedManager(t)
	r, host := createRoom(t, m, "external")
	check := func(left time.Duration) {
		t.Helper()
		out := r.Project(host)
		deadline, ok := out["waiting_deadline"].(time.Time)
		if !ok || deadline.Sub(out["server_time"].(time.Time)) != left {
			t.Fatalf("開始期限が不正です: %v / %v", deadline, out["server_time"])
		}
	}
	check(waitingRoomTTL)
	clock.Add(time.Minute)
	guest, _ := m.GetOrCreateSession("")
	if _, err := m.Join(r, guest, "友達", "participate", "rental", "", ""); err != nil {
		t.Fatal(err)
	}
	check(rentalWaitingTTL)
	if err := m.Leave(r, guest); err != nil {
		t.Fatal(err)
	}
	check(waitingRoomTTL - time.Minute)
	if err := m.Close(r, host); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Project(host)["waiting_deadline"]; ok {
		t.Fatal("閉室後も開始期限が残っています")
	}
}

func TestShutdownClosesWaitingSeatsAndStopsSweep(t *testing.T) {
	m, _, _ := newClockedManager(t)
	r, _ := createRoom(t, m, "external")
	client, err := dialSeat(t, m, r.ID, r.Seats[0].Token)
	if err != nil {
		t.Fatal(err)
	}
	m.BeginShutdown()
	m.BeginShutdown()
	expectClosed(t, client)
	select {
	case <-m.stopSweep:
	default:
		t.Fatal("停止時に定期処理が残っています")
	}
	if status(r) != StatusClosed {
		t.Fatal("停止時に待機部屋が残っています")
	}
}

func TestRoomLookupDoesNotWaitForOtherReplay(t *testing.T) {
	m, _, _ := newClockedManager(t)
	r, _ := createRoom(t, m, "external")
	slow, _ := createRoom(t, m, "external")
	slow.mu.Lock()
	defer slow.mu.Unlock()
	found := make(chan *Room, 1)
	go func() { found <- m.GetRoom(r.ID) }()
	select {
	case got := <-found:
		if got != r {
			t.Fatal("指定した部屋が取得できません")
		}
	case <-time.After(time.Second):
		t.Fatal("他の部屋の読込に巻き込まれました")
	}
}
