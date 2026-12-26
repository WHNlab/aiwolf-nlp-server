package room

import (
	"sort"
	"sync"
	"testing"
	"time"
)

func TestUpdateRentalWaitsForSlotReservation(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, host := createRoom(t, m, "rental")

	// ルーム作成が空き枠を確保している間を再現する。
	m.rentalMu.Lock()
	done := make(chan error, 1)
	go func() { done <- m.UpdateRental(r, host, "", "新名", "") }()
	select {
	case <-done:
		m.rentalMu.Unlock()
		t.Fatal("空き枠の確保中に席を更新しました")
	case <-time.After(100 * time.Millisecond):
	}
	m.rentalMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestJoinClearsPreviousRentalError(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, _ := createRoom(t, m, "external")
	r.mu.Lock()
	for _, s := range r.Seats {
		if s.UserID == "" {
			s.RentalError = "前の利用者の失敗理由"
		}
	}
	r.mu.Unlock()
	guest, _ := m.GetOrCreateSession("")
	member, err := m.Join(r, guest, "友達", "participate", "rental", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if seat := r.seatByUser(member.UserID); seat.RentalError != "" {
		t.Fatalf("前の利用者のエラーが残っています: %q", seat.RentalError)
	}
}

func TestSessionNameIsRaceFree(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, host := createRoom(t, m, "external")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			m.Join(r, host, "主催者", "spectate", "", "", "")
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			r.Project(host)
		}
	}()
	wg.Wait()
}

func TestLeaveByHostNotifiesSubscribers(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, host := createRoom(t, m, "external")
	ch, cancel, ok := m.Subscribe(r, nil)
	if !ok {
		t.Fatal("購読できません")
	}
	defer cancel()
	if err := m.Leave(r, host); err != nil {
		t.Fatal(err)
	}
	if payload, ok := <-ch; !ok || len(payload) == 0 {
		t.Fatal("閉室が通知されずに購読が閉じました")
	}
}

func TestSpectatorCanSwitchToParticipant(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, _ := createRoom(t, m, "external")
	guest, _ := m.GetOrCreateSession("")
	if _, err := m.Join(r, guest, "観戦", "spectate", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Join(r, guest, "観戦", "unknown", "", "", ""); err != ErrInvalidInput {
		t.Fatalf("未知のmodeを受け付けました: %v", err)
	}
	member, err := m.Join(r, guest, "参加", "participate", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if member.SeatID == "" {
		t.Fatal("席が割り当てられていません")
	}
}

func TestRoomIDsAreNotPredictable(t *testing.T) {
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = newRoomID()
	}
	// 単調増加の乱数列なら生成順に並ぶ。
	if sort.StringsAreSorted(ids) {
		t.Fatal("ルームIDが生成順に予測できます")
	}
}

func TestFinishedRoomReleasesConnections(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, _ := createRoom(t, m, "external")
	r.mu.Lock()
	defer r.mu.Unlock()
	m.releaseGameLocked(r)
	for _, s := range r.Seats {
		if _, ok := m.seatTokens.Load(s.Token); ok {
			t.Fatal("席トークンが残っています")
		}
	}
}

func TestSessionsAreBounded(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	_, host := createRoom(t, m, "external")
	for range maxSessions + 100 {
		m.GetOrCreateSession("")
	}
	m.mu.Lock()
	n := len(m.sessions)
	m.mu.Unlock()
	if n > maxSessions {
		t.Fatalf("セッションが上限を超えています: %d", n)
	}
	if m.Session(host.Token) == nil {
		t.Fatal("参加中のセッションを破棄しました")
	}
}

func TestStartWithoutConnectionsReportsNotReady(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, host := createRoom(t, m, "external")
	// 人数の確認後に接続が失われた状態を再現する。
	r.mu.Lock()
	for _, s := range r.Seats {
		s.Connected = true
	}
	r.mu.Unlock()
	if err := m.Start(r, host); err != ErrNotReady {
		t.Fatalf("開始できないことが返りません: %v", err)
	}
	if status(r) != StatusWaiting {
		t.Fatal("待機状態に戻っていません")
	}
}

func TestRoomNamesAndSeatsStayLocalToSuccessfulJoins(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	r, _ := createRoom(t, m, "external")
	viewer, _ := m.GetOrCreateSession("")
	if _, err := m.CreateRoom(viewer, CreateParams{UserName: "不正", AgentCount: 5, Mode: "unknown"}); err != ErrInvalidInput {
		t.Fatalf("不正な参加方法でルームを作成できました: %v", err)
	}
	if _, err := m.Join(r, viewer, "観戦者", "spectate", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateRoom(viewer, CreateParams{UserName: "別室の名前", AgentCount: 5}); err != nil {
		t.Fatal(err)
	}
	for range r.AgentCnt - 1 {
		other, _ := m.GetOrCreateSession("")
		if _, err := m.Join(r, other, "友達", "participate", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Join(r, viewer, "参加失敗", "participate", "", "", ""); err != ErrRoomFull {
		t.Fatalf("満室での参加結果が不正です: %v", err)
	}
	v := r.Project(viewer)["viewer"].(map[string]any)
	if v["user_name"] != "観戦者" || v["own_seat"] != "" || viewer.Name() != "別室の名前" {
		t.Fatalf("他のルームへの参加や失敗した操作で名前・席が変わりました: %v", v)
	}
}
