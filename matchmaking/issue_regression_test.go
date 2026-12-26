package matchmaking

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/gorilla/websocket"
)

// newWSServer はアップグレードした接続をチャネルで返すテストサーバを立てる。
func newWSServer(t *testing.T) (*httptest.Server, chan *websocket.Conn) {
	upgrader := websocket.Upgrader{}
	srvCh := make(chan *websocket.Conn, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		srvCh <- c
	}))
	t.Cleanup(srv.Close)
	return srv, srvCh
}

// newTestConnection はNAME応答を済ませた実在のWebSocket接続を作る。
// keepReading=trueならクライアント側が読み続けてPingへ自動応答する。
func newTestConnection(t *testing.T, srv *httptest.Server, srvCh chan *websocket.Conn, name string, keepReading bool) (model.Connection, *websocket.Conn) {
	t.Helper()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("WebSocket接続に失敗しました: %v", err)
	}
	t.Cleanup(func() { client.Close() })

	var server *websocket.Conn
	select {
	case server = <-srvCh:
	case <-time.After(2 * time.Second):
		t.Fatal("サーバ側接続の受け入れがタイムアウトしました")
	}
	t.Cleanup(func() { server.Close() })

	connCh := make(chan *model.Connection, 1)
	errCh := make(chan error, 1)
	go func() {
		c, err := model.NewConnection(server, nil)
		if err != nil {
			errCh <- err
			return
		}
		connCh <- c
	}()
	if _, _, err := client.ReadMessage(); err != nil {
		t.Fatalf("NAMEリクエストの受信に失敗しました: %v", err)
	}
	if err := client.WriteMessage(websocket.TextMessage, []byte(name)); err != nil {
		t.Fatalf("NAME応答の送信に失敗しました: %v", err)
	}
	var conn *model.Connection
	select {
	case conn = <-connCh:
	case err := <-errCh:
		t.Fatalf("接続の確立に失敗しました: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("接続の確立がタイムアウトしました")
	}
	if keepReading {
		go func() {
			for {
				if _, _, err := client.ReadMessage(); err != nil {
					return
				}
			}
		}()
	}
	return *conn, client
}

func newOptimizerWithMatches(t *testing.T, matches []model.MatchWeight) *MatchOptimizer {
	t.Helper()
	mo := &MatchOptimizer{
		store:            store.NewFileMatchOptimizerStore(filepath.Join(t.TempDir(), "optimizer.json")),
		TeamCount:        5,
		GameCount:        5,
		RoleNumMap:       map[model.Role]int{model.R_VILLAGER: 5},
		IdxTeamMap:       map[int]string{},
		ScheduledMatches: matches,
	}
	return mo
}

// issue#7: 重みのあるマッチが残っていなくてもinfinite_loopでデッドロックしないこと。
// 旧実装はGetMatchesがロック保持中にappend()で同じRWmutexを再取得して詰まった。
func TestReserveMatchNoDeadlockOnInfiniteLoop(t *testing.T) {
	mo := newOptimizerWithMatches(t, []model.MatchWeight{
		{ID: "m1", State: model.MatchStateScheduled, Weight: 0, RoleIdxs: map[model.Role][]int{model.R_VILLAGER: {0, 1, 2, 3, 4}}},
	})
	mo.InfiniteLoop = true
	wr := &WaitingRoom{agentCount: 5}

	done := make(chan struct{})
	go func() {
		defer close(done)
		// 接続が揃わなくても戻ればよい。デッドロックしないことの確認
		_, _, _ = mo.ReserveMatch(wr)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ReserveMatchがデッドロックしました")
	}
}

// issue#29: 同じ対戦表を2回予約すると別々のマッチIDが振られること。
func TestReserveMatchAssignsDistinctIDs(t *testing.T) {
	srv, srvCh := newWSServer(t)
	mo := newOptimizerWithMatches(t, []model.MatchWeight{
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {0}}),
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {0}}),
	})
	mo.IdxTeamMap[0] = "teamA"

	wr := &WaitingRoom{agentCount: 5}
	conn1, _ := newTestConnection(t, srv, srvCh, "a1", false)
	conn2, _ := newTestConnection(t, srv, srvCh, "a2", false)
	wr.AddConnection("teamA", conn1)
	wr.AddConnection("teamA", conn2)

	id1, conns1, err := mo.ReserveMatch(wr)
	if err != nil {
		t.Fatalf("1回目の予約に失敗しました: %v", err)
	}
	id2, conns2, err := mo.ReserveMatch(wr)
	if err != nil {
		t.Fatalf("2回目の予約に失敗しました: %v", err)
	}
	if id1 == "" || id2 == "" {
		t.Fatal("マッチIDが採番される必要があります")
	}
	if id1 == id2 {
		t.Errorf("同一対戦表でも予約ごとに異なるIDになる必要があります: %s", id1)
	}
	if len(conns1) != 1 || len(conns2) != 1 {
		t.Fatal("各予約は別の接続を取得する必要があります")
	}
	// 両方とも進行中になっている
	inProgress := 0
	for _, m := range mo.ScheduledMatches {
		if m.State == model.MatchStateInProgress {
			inProgress++
		}
	}
	if inProgress != 2 {
		t.Errorf("2件が進行中である必要があります: %d", inProgress)
	}
}

// issue#29: 失敗したマッチは重み0で予約待ちに戻り、後回しで再試行されること。
func TestMatchFailureReturnsScheduledWithZeroWeight(t *testing.T) {
	srv, srvCh := newWSServer(t)
	mo := newOptimizerWithMatches(t, []model.MatchWeight{
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {0}}),
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {1}}),
	})
	mo.IdxTeamMap[0] = "teamA"
	mo.IdxTeamMap[1] = "teamB"
	// m2を失敗扱いにする
	mo.ScheduledMatches[1].Weight = 0

	wr := &WaitingRoom{agentCount: 5}
	connB, _ := newTestConnection(t, srv, srvCh, "b1", false)
	wr.AddConnection("teamB", connB)

	// teamAの接続がないため重み1のm1は準備できず、重み0のm2が選ばれる
	id, _, err := mo.ReserveMatch(wr)
	if err != nil {
		t.Fatalf("重み0のマッチも最後に再試行される必要があります: %v", err)
	}
	if id != mo.ScheduledMatches[1].ID {
		t.Errorf("重み0のマッチが選ばれる必要があります: %s", id)
	}

	// 失敗報告で予約待ちに戻る
	connB2, _ := newTestConnection(t, srv, srvCh, "b2", false)
	wr.AddConnection("teamB", connB2)
	mo.SetMatchFailureByID(id)
	if mo.ScheduledMatches[1].State != model.MatchStateScheduled || mo.ScheduledMatches[1].Weight != 0 {
		t.Errorf("失敗したマッチは重み0の予約待ちに戻る必要があります: %+v", mo.ScheduledMatches[1])
	}

	// 終了報告で履歴へ移る
	id2, _, err := mo.ReserveMatch(wr)
	if err != nil || id2 != id {
		t.Fatalf("失敗で戻ったマッチが再予約される必要があります: id=%v err=%v", id2, err)
	}
	mo.SetMatchEndByID(id2)
	if len(mo.EndedMatches) != 1 {
		t.Fatalf("終了したマッチが履歴に入る必要があります: %v", mo.EndedMatches)
	}
	for _, m := range mo.ScheduledMatches {
		if m.ID == id2 {
			t.Error("終了したマッチはスケジュールから除かれる必要があります")
		}
	}
}

// issue#29: id/stateを持たない古い保存形式が読み込めること。
func TestUnmarshalLegacyScheduledMatches(t *testing.T) {
	legacy := `{
		"infinite_loop": false,
		"team_count": 2,
		"game_count": 1,
		"role_num_map": {"VILLAGER": 2},
		"idx_team_map": {"0": "teamA"},
		"scheduled_matches": [{"role_idxs": {"VILLAGER": [0, 1]}, "weight": 1.0}],
		"ended_matches": []
	}`
	var mo MatchOptimizer
	if err := json.Unmarshal([]byte(legacy), &mo); err != nil {
		t.Fatalf("旧形式の読み込みに失敗しました: %v", err)
	}
	if len(mo.ScheduledMatches) != 1 {
		t.Fatalf("マッチが読み込まれる必要があります: %d", len(mo.ScheduledMatches))
	}
	m := mo.ScheduledMatches[0]
	if m.ID == "" {
		t.Error("旧形式のマッチにはIDが補完される必要があります")
	}
	if m.State != model.MatchStateScheduled {
		t.Errorf("旧形式のマッチは予約待ちとして扱う必要があります: %v", m.State)
	}
}

// issue#29: 中断前に進行中だったマッチは読み込み時に予約待ちへ戻ること。
func TestNewMatchOptimizerResetsInProgressOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "optimizer.json")
	data := `{
		"infinite_loop": false,
		"team_count": 2,
		"game_count": 1,
		"role_num_map": {"VILLAGER": 2},
		"idx_team_map": {"0": "teamA"},
		"scheduled_matches": [{"id": "m1", "state": "in_progress", "role_idxs": {"VILLAGER": [0, 1]}, "weight": 1.0}],
		"ended_matches": []
	}`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("テストファイルの作成に失敗しました: %v", err)
	}
	var cfg model.Config
	cfg.Matching.OutputPath = path
	cfg.Matching.TeamCount = 2
	cfg.Matching.GameCount = 1
	cfg.Game.AgentCount = 2
	cfg.Logic.Roles = map[int]map[string]int{
		2: {"VILLAGER": 2},
	}
	mo, err := NewMatchOptimizer(cfg)
	if err != nil {
		t.Fatalf("読み込みに失敗しました: %v", err)
	}
	if mo.ScheduledMatches[0].State != model.MatchStateScheduled {
		t.Errorf("進行中のマッチは予約待ちに戻る必要があります: %v", mo.ScheduledMatches[0].State)
	}
}

// issue#28: 空チーム名は登録せず、未登録チームidxを含むマッチはスキップすること。
func TestEmptyAndUnregisteredTeamsAreSkipped(t *testing.T) {
	srv, srvCh := newWSServer(t)
	mo := newOptimizerWithMatches(t, []model.MatchWeight{
		model.NewMatchWeight(map[model.Role][]int{model.R_VILLAGER: {0}}),
	})
	mo.UpdateTeam("")
	if len(mo.IdxTeamMap) != 0 {
		t.Fatal("空のチーム名は登録されない必要があります")
	}

	wr := &WaitingRoom{agentCount: 5}
	conn, _ := newTestConnection(t, srv, srvCh, "a1", false)
	wr.AddConnection("teamA", conn)

	// idx 0は未登録のため予約できない
	if _, _, err := mo.ReserveMatch(wr); err == nil {
		t.Error("未登録チームを含むマッチは予約できない必要があります")
	}

	mo.UpdateTeam("teamA")
	id, conns, err := mo.ReserveMatch(wr)
	if err != nil {
		t.Fatalf("登録後は予約できる必要があります: %v", err)
	}
	if id == "" || len(conns[model.R_VILLAGER]) != 1 {
		t.Error("登録済みチームの接続が取得される必要があります")
	}
}

// issue#28: チーム毎の必要数が揃うまで接続を取り出さないこと。
func TestTakeConnectionsRequiresFullCounts(t *testing.T) {
	srv, srvCh := newWSServer(t)
	wr := &WaitingRoom{agentCount: 5}
	conn, _ := newTestConnection(t, srv, srvCh, "a1", false)
	wr.AddConnection("teamA", conn)

	// 同一チームが2枠必要なマッチに1接続しかない → 不成立で接続は保持される
	match := map[model.Role][]string{model.R_VILLAGER: {"teamA", "teamA"}}
	if _, ok := wr.TakeConnectionsIfReady(match); ok {
		t.Fatal("必要数が足りないマッチは成立しない必要があります")
	}
	if _, ok := wr.TakeConnectionsIfReady(map[model.Role][]string{model.R_VILLAGER: {"teamA"}}); !ok {
		t.Fatal("失敗時に接続が失われてはいけません")
	}
}

// issue#26: 追加前に切断された接続も部屋に残らないこと。
func TestDeadConnectionRemovedFromWaitingRoom(t *testing.T) {
	srv, srvCh := newWSServer(t)
	wr := &WaitingRoom{agentCount: 1, selfMatch: true}
	conn, client := newTestConnection(t, srv, srvCh, "a1", false)

	// 追加前に切断
	client.Close()
	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("切断が検知される必要があります")
	}

	wr.AddConnection("teamA", conn)
	if _, err := wr.GetConnections(); err == nil {
		t.Error("切断済みの接続は取り出せない必要があります")
	}
	if _, ok := wr.TakeConnectionsIfReady(map[model.Role][]string{model.R_VILLAGER: {"teamA"}}); ok {
		t.Error("切断済みの接続はマッチ成立に使えない必要があります")
	}
	// 除去しただけではソケットが残るため、閉じられていることも確認する
	if err := conn.Conn.UnderlyingConn().SetDeadline(time.Now()); err == nil {
		t.Error("除去した接続は閉じられる必要があります")
	}
}

// issue#26: 追加後に切断された接続も監視goroutineが除くこと。
func TestConnectionDyingAfterAddIsRemoved(t *testing.T) {
	srv, srvCh := newWSServer(t)
	wr := &WaitingRoom{agentCount: 1, selfMatch: true}
	conn, client := newTestConnection(t, srv, srvCh, "a1", false)
	wr.AddConnection("teamA", conn)

	client.Close()
	// 監視goroutineの削除を待つ
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := wr.GetConnections(); err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("切断された接続が待機部屋から削除される必要があります")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// issue#26: Pingに応答しない待機中接続は落ちるが、ゲーム開始で停止した接続は生きること。
func TestWaitingPingIgnoredDroppedButInGameKept(t *testing.T) {
	oldPing, oldPong := model.PingInterval, model.PongTimeout
	model.PingInterval, model.PongTimeout = 20*time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() { model.PingInterval, model.PongTimeout = oldPing, oldPong })

	srv, srvCh := newWSServer(t)
	wr := &WaitingRoom{agentCount: 1, selfMatch: true}

	// 読み取りを止めるクライアントはPongを返さない → 待機中に落ちる
	deadConn, _ := newTestConnection(t, srv, srvCh, "a1", false)
	wr.AddConnection("teamA", deadConn)
	// 読み続けるクライアントはPongを返す → 待機中も生きる
	liveConn, liveClient := newTestConnection(t, srv, srvCh, "a2", true)
	wr.AddConnection("teamB", liveConn)
	// ゲーム開始（エージェント化）でPing監視が外れる → Pongなしでも生きる
	gameConn, gameClient := newTestConnection(t, srv, srvCh, "a3", false)
	wr.AddConnection("teamC", gameConn)
	_ = model.NewAgent(1, model.R_VILLAGER, gameConn)

	select {
	case <-deadConn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Pingに応答しない待機中の接続が切断される必要があります")
	}

	select {
	case <-liveConn.Done():
		t.Fatal("Pongを返す待機中の接続が切断されてはいけません")
	case <-time.After(200 * time.Millisecond):
	}
	select {
	case <-gameConn.Done():
		t.Fatal("ゲーム中の接続がPing無応答で切断されてはいけません")
	case <-time.After(200 * time.Millisecond):
	}

	// 変数を戻す前に接続goroutineの変数参照が済むよう、終了を待つ
	for _, p := range []struct {
		conn   model.Connection
		client *websocket.Conn
	}{{liveConn, liveClient}, {gameConn, gameClient}} {
		p.client.Close()
		select {
		case <-p.conn.Done():
		case <-time.After(2 * time.Second):
			t.Error("接続の終了を待てませんでした")
		}
	}
}
