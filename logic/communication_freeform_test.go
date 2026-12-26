package logic

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer"
	"github.com/gorilla/websocket"
)

// newFreeformTestServer はアップグレードしたサーバ側 conn を connCh へ渡す。
func newFreeformTestServer(t *testing.T) (*httptest.Server, chan *websocket.Conn) {
	t.Helper()
	connCh := make(chan *websocket.Conn, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- c
	}))
	t.Cleanup(srv.Close)
	return srv, connCh
}

func dialFreeformAgent(t *testing.T, srv *httptest.Server, connCh chan *websocket.Conn, idx int, name string) (*websocket.Conn, *model.Agent) {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("接続に失敗しました: %v", err)
	}
	t.Cleanup(func() { client.Close() })

	done := make(chan struct{})
	var conn *model.Connection
	var connErr error
	go func() {
		defer close(done)
		serverConn := <-connCh
		header := http.Header{}
		conn, connErr = model.NewConnection(serverConn, &header)
	}()
	if _, _, err := client.ReadMessage(); err != nil {
		t.Fatalf("NAMEリクエストの受信に失敗しました: %v", err)
	}
	if err := client.WriteMessage(websocket.TextMessage, []byte(name+"\n")); err != nil {
		t.Fatalf("NAMEレスポンスの送信に失敗しました: %v", err)
	}
	<-done
	if connErr != nil {
		t.Fatalf("コネクションの確立に失敗しました: %v", connErr)
	}
	return client, model.NewAgent(idx, model.R_VILLAGER, *conn)
}

func newFreeformTestGame(agents []*model.Agent, durationMs int) *Game {
	var config model.Config
	config.Server.Timeout.Action = 2 * time.Second
	config.Server.Timeout.Response = 2 * time.Second
	config.Server.Timeout.Acceptable = 200 * time.Millisecond
	gs := model.NewInitializeGameStatus(agents)
	setting := &model.Setting{AgentCount: len(agents)}
	setting.Talk.Duration = &durationMs
	setting.Talk.MaxCount.PerAgent = 10
	setting.Talk.MaxCount.PerDay = 100
	return &Game{
		id:           "test-freeform",
		agents:       agents,
		ruleset:      model.NewRulesetView(config),
		setting:      model.NewSettingView(setting),
		currentDay:   1,
		isDaytime:    true,
		gameStatuses: map[int]*model.GameStatus{1: &gs},
		obs:          observer.NoopObserver{},
	}
}

// Issue #38: 全員が終了または切断したらフェーズ満了を待たずに早期終了し、
// 切断者の HasError だけが立つこと。
func TestFreeformEarlyExitOnDisconnect(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	c1, a1 := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	c2, a2 := dialFreeformAgent(t, srv, connCh, 2, "teamB")

	agents := []*model.Agent{a1, a2}
	s := newCommunicationSession(newFreeformTestGame(agents, 8000), model.R_TALK, agents)

	done := make(chan struct{})
	go func() {
		s.runFreeform()
		close(done)
	}()

	if err := c1.WriteMessage(websocket.TextMessage, []byte("Over")); err != nil {
		t.Fatalf("発言の送信に失敗しました: %v", err)
	}
	if err := c2.UnderlyingConn().Close(); err != nil {
		t.Fatalf("切断に失敗しました: %v", err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("全員終了後もフェーズが早期終了しませんでした")
	}
	if !a2.HasError {
		t.Fatal("切断したエージェントの HasError が立っていません")
	}
	if a1.HasError {
		t.Fatal("正常に終了したエージェントの HasError が立ちました")
	}
}

// Issue #38: フェーズ中の切断と発言が競合してもデータ競合なく終了し、
// 残り発言回数が負にならないこと。-race 前提の回帰テスト。
func TestFreeformDisconnectDuringTalks(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	c1, a1 := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	c2, a2 := dialFreeformAgent(t, srv, connCh, 2, "teamB")

	agents := []*model.Agent{a1, a2}
	s := newCommunicationSession(newFreeformTestGame(agents, 600), model.R_TALK, agents)

	go func() {
		for i := 0; i < 6; i++ {
			if err := c1.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		c1.WriteMessage(websocket.TextMessage, []byte("Over"))
	}()
	go func() {
		time.Sleep(150 * time.Millisecond)
		c2.UnderlyingConn().Close()
	}()

	s.runFreeform()

	if !a2.HasError {
		t.Fatal("切断したエージェントの HasError が立っていません")
	}
	for agent, remain := range s.remainCountMap {
		if remain < 0 {
			t.Fatalf("残り発言回数が負になりました: agent=%v remain=%d", agent.GameName, remain)
		}
	}
}

// Issue #38: 送信失敗で配信goroutineが HasError を書いても、受信goroutineのログ出力と
// 競合しないこと。-race 前提の回帰テスト。
func TestListenForTalksDoesNotReadHasError(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	client, agent := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	agents := []*model.Agent{agent}
	s := newCommunicationSession(newFreeformTestGame(agents, 1000), model.R_TALK, agents)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	talks := make(chan *TalkSubmission, 10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.listenForTalks(ctx, agent, talks)
	}()

	if err := client.WriteMessage(websocket.TextMessage, []byte("Over")); err != nil {
		t.Fatalf("発言の送信に失敗しました: %v", err)
	}
	// 送信より前に書くと通信を介して同期され、競合を検出できない
	agent.HasError = true
	<-done
	if len(talks) != 1 {
		t.Fatalf("発言が届いていません: %d", len(talks))
	}
}

// Issue #77: per_agent:0 では誰も発言できないため、最初の受信を待たずに早期終了すること。
func TestFreeformEarlyExitWhenPerAgentZero(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	_, a1 := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	_, a2 := dialFreeformAgent(t, srv, connCh, 2, "teamB")
	agents := []*model.Agent{a1, a2}
	g := newFreeformTestGame(agents, 30000)
	duration := 30000
	setting := &model.Setting{AgentCount: 2}
	setting.Talk.Duration = &duration
	setting.Talk.MaxCount.PerAgent = 0
	setting.Talk.MaxCount.PerDay = 100
	g.setting = model.NewSettingView(setting)

	s := newCommunicationSession(g, model.R_TALK, agents)
	done := make(chan struct{})
	go func() {
		s.runFreeform()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("per_agent:0 のフェーズが早期終了しませんでした")
	}
}

// Issue #77: 残り文字数が0なら発言回数が残っていても早期終了すること。
func TestFreeformEarlyExitWhenLengthExhausted(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	_, a1 := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	_, a2 := dialFreeformAgent(t, srv, connCh, 2, "teamB")
	agents := []*model.Agent{a1, a2}
	g := newFreeformTestGame(agents, 30000)
	duration := 30000
	perAgentLength := 0
	setting := &model.Setting{AgentCount: 2}
	setting.Talk.Duration = &duration
	setting.Talk.MaxCount.PerAgent = 5
	setting.Talk.MaxCount.PerDay = 100
	setting.Talk.MaxLength.PerAgent = &perAgentLength
	g.setting = model.NewSettingView(setting)

	s := newCommunicationSession(g, model.R_TALK, agents)
	done := make(chan struct{})
	go func() {
		s.runFreeform()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("残り文字数0のフェーズが早期終了しませんでした")
	}
}

// Issue #77: 全員が発言なしに切断した場合も早期終了すること。
func TestFreeformEarlyExitWhenAllDisconnected(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	c1, a1 := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	c2, a2 := dialFreeformAgent(t, srv, connCh, 2, "teamB")
	agents := []*model.Agent{a1, a2}
	s := newCommunicationSession(newFreeformTestGame(agents, 30000), model.R_TALK, agents)

	done := make(chan struct{})
	go func() {
		s.runFreeform()
		close(done)
	}()
	c1.UnderlyingConn().Close()
	c2.UnderlyingConn().Close()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("全員切断後もフェーズが早期終了しませんでした")
	}
	if !a1.HasError || !a2.HasError {
		t.Fatal("切断したエージェントの HasError が立っていません")
	}
}

// 切断直前の発言が、切断通知より先に渡されること。
func TestListenForTalksDeliversTalkBeforeDisconnect(t *testing.T) {
	srv, connCh := newFreeformTestServer(t)
	client, agent := dialFreeformAgent(t, srv, connCh, 1, "teamA")
	agents := []*model.Agent{agent}
	s := newCommunicationSession(newFreeformTestGame(agents, 1000), model.R_TALK, agents)

	for _, text := range []string{"one", "two"} {
		if err := client.WriteMessage(websocket.TextMessage, []byte(text)); err != nil {
			t.Fatalf("発言の送信に失敗しました: %v", err)
		}
	}
	client.Close()
	<-agent.Done()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	talks := make(chan *TalkSubmission, 10)
	s.listenForTalks(ctx, agent, talks)
	close(talks)

	var got []string
	for submission := range talks {
		if submission.Disconnected {
			got = append(got, "切断")
			continue
		}
		got = append(got, submission.Text)
	}
	if strings.Join(got, ",") != "one,two,切断" {
		t.Fatalf("発言と切断の順序が正しくありません: %v", got)
	}
}
