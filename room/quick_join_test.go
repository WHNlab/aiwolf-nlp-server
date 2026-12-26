package room

import (
	"sync"
	"testing"
	"time"
)

func TestQuickJoinConcurrent(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	var wg sync.WaitGroup
	for range 15 {
		sess, _ := m.GetOrCreateSession("")
		wg.Go(func() {
			p := QuickJoinParams{Name: "参加者"}
			r, result, err := m.QuickJoin(sess, p, nil)
			if err != nil || result != "joined" && result != "created" {
				t.Errorf("参加失敗: %v %s", err, result)
				return
			}
			again, result, err := m.QuickJoin(sess, p, func() bool { return false })
			if err != nil || again != r || result != "already_joined" {
				t.Errorf("再参加失敗: %v %s", err, result)
			}
		})
	}
	wg.Wait()
	rooms := m.ListRooms("active", "")
	if len(rooms) != 3 {
		t.Fatalf("部屋数: %d", len(rooms))
	}
	for _, r := range rooms {
		if r["participants"] != 5 || r["open_seats"] != 0 || r["joinable"] != false {
			t.Fatal(r)
		}
	}
}

func TestQuickJoinPriorityAndExpiry(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	now := time.Now()
	m.now = func() time.Time { return now }
	create := func(public bool) *Room {
		s, _ := m.GetOrCreateSession("")
		r, err := m.CreateRoom(s, CreateParams{UserName: "主", Public: public, AgentCount: 5})
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		return r
	}
	expired := create(true)
	now = now.Add(waitingRoomTTL)
	private := create(false)
	older, newer := create(true), create(true)
	join := func(want *Room) {
		s, _ := m.GetOrCreateSession("")
		r, result, err := m.QuickJoin(s, QuickJoinParams{Name: "参加者"}, func() bool { return false })
		if r != want || err != nil || result != "joined" {
			t.Fatalf("候補の選択失敗: %s %v", result, err)
		}
	}
	join(older)
	for range 2 {
		s, _ := m.GetOrCreateSession("")
		if _, err := m.Join(newer, s, "友人", "participate", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	join(newer)
	if private.Project(nil)["participants"] != 1 || expired.Project(nil)["status"] != "closed" {
		t.Fatal("非公開または期限切れの部屋に参加しました")
	}
}

func TestQuickJoinRentalCapacity(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	host, _ := m.GetOrCreateSession("")
	p := CreateParams{UserName: "主", Public: true, AgentCount: 5, AgentSource: "rental", RentalAgents: make([]RentalAgent, 4)}
	if _, err := m.CreateRoom(host, p); err != ErrInvalidInput {
		t.Fatal(err)
	}
	p.RentalAgents = p.RentalAgents[:3]
	if _, err := m.CreateRoom(host, p); err != nil {
		t.Fatal(err)
	}
	caps := m.RentalCapabilities()
	if caps["total_slots"] != 3 || caps["full"] != true || caps["available"] != false {
		t.Fatal(caps)
	}
	s, _ := m.GetOrCreateSession("")
	if _, _, err := m.QuickJoin(s, QuickJoinParams{Name: "友人", AgentSource: "rental"}, nil); err != ErrRentalUnavailable {
		t.Fatal(err)
	}
	if m.ListRooms("active", "")[0]["participants"] != 3 {
		t.Fatal("レンタルの席数が一致しません")
	}
}

func TestQuickJoinDefaultAndCreationLimit(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	delete(m.base.Logic.Roles, 5)
	caps := m.RentalCapabilities()
	if caps["available"] != false || caps["full"] != false || caps["available_slots"] != 0 || len(caps["supported_counts"].([]int)) != 0 {
		t.Fatal("5人村がない場合にレンタルAIを選べます", caps)
	}
	s, _ := m.GetOrCreateSession("")
	p := QuickJoinParams{Name: "主"}
	if _, _, err := m.QuickJoin(s, p, func() bool { return false }); err != ErrCreateRateLimited || len(m.ListRooms("active", "")) != 0 {
		t.Fatal(err)
	}
	r, result, err := m.QuickJoin(s, p, nil)
	if err != nil || result != "created" || r.AgentCnt != 7 {
		t.Fatal(err, result)
	}
	m.BeginShutdown()
	if _, _, err := m.QuickJoin(s, p, nil); err != ErrShuttingDown {
		t.Fatal(err)
	}
}
