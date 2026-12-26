package logic

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer"
	"github.com/gorilla/websocket"
)

type trackingObserver struct {
	observer.NoopObserver
	mu             sync.Mutex
	ownerMessages  []string
	publicPhases   []model.PublicPhase
	requests       []string
	gameEndWinSide *model.Team
}

func (o *trackingObserver) OnOwnerMessage(_ string, _ int, _ model.AgentView, message string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ownerMessages = append(o.ownerMessages, message)
}

func (o *trackingObserver) OnPublicPhase(_ string, phase model.PublicPhase, _ int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.publicPhases = append(o.publicPhases, phase)
}

func (o *trackingObserver) OnRequest(_ string, _ model.AgentView, request json.RawMessage) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var p struct {
		Request string `json:"request"`
	}
	_ = json.Unmarshal(request, &p)
	o.requests = append(o.requests, p.Request)
}

func (o *trackingObserver) OnGameEnd(_ string, winSide model.Team, _ model.GameState) {
	o.mu.Lock()
	defer o.mu.Unlock()
	w := winSide
	o.gameEndWinSide = &w
}

func (o *trackingObserver) publicPhaseCount(phase model.PublicPhase) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, p := range o.publicPhases {
		if p == phase {
			n++
		}
	}
	return n
}

func (o *trackingObserver) sortedOwnerMessages() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := append([]string{}, o.ownerMessages...)
	sort.Strings(out)
	return out
}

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

// newTestAgent はNAME応答を済ませた実在の接続からエージェントを作る。
// responderが非nilならクライアント側で要求に応答する。
func newTestAgent(t *testing.T, srv *httptest.Server, srvCh chan *websocket.Conn, idx int, name string, role model.Role, responder func(reqType string) (string, bool)) (*model.Agent, *websocket.Conn) {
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
	if responder != nil {
		go func() {
			for {
				_, data, err := client.ReadMessage()
				if err != nil {
					return
				}
				var p struct {
					Request string `json:"request"`
				}
				if json.Unmarshal(data, &p) != nil {
					continue
				}
				if resp, ok := responder(p.Request); ok {
					_ = client.WriteMessage(websocket.TextMessage, []byte(resp))
				}
			}
		}()
	}
	return model.NewAgent(idx, role, *conn), client
}

// newTestGame は最小構成のGameを組み立てる。
func newTestGame(agents []*model.Agent, dayPhases, nightPhases []model.Phase, obs observer.GameObserver) *Game {
	var cfg model.Config
	cfg.Game.MaxDay = -1
	cfg.Server.MaxContinueErrorRatio = 1.0
	cfg.Server.Timeout.Action = 500 * time.Millisecond
	cfg.Server.Timeout.Response = 500 * time.Millisecond
	cfg.Server.Timeout.Acceptable = 500 * time.Millisecond
	cfg.Logic.DayPhases = dayPhases
	cfg.Logic.NightPhases = nightPhases
	roleNumMap := make(map[model.Role]int)
	for _, a := range agents {
		roleNumMap[a.Role]++
	}
	setting := &model.Setting{AgentCount: len(agents), RoleNumMap: roleNumMap}
	gs := model.NewInitializeGameStatus(agents)
	return &Game{
		id:                "test-game",
		agents:            agents,
		winSide:           model.T_NONE,
		ruleset:           model.NewRulesetView(cfg),
		setting:           model.NewSettingView(setting),
		currentDay:        0,
		gameStatuses:      map[int]*model.GameStatus{0: &gs},
		lastTalkIdxMap:    make(map[*model.Agent]int),
		lastWhisperIdxMap: make(map[*model.Agent]int),
		obs:               obs,
	}
}

// issue#9: 拡張応答の解析規則。response/noteのキーを持つJSONオブジェクトは拡張形式。
func TestParseAgentResponse(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		wantText string
		wantNote string
	}{
		{"plain text", "こんにちは", "こんにちは", ""},
		{"empty", "", "", ""},
		{"extended both", `{"response":"hi","note":"secret"}`, "hi", "secret"},
		{"note only", `{"note":"secret"}`, "", "secret"},
		{"response only", `{"response":"hi"}`, "hi", ""},
		{"null response", `{"response":null,"note":"n"}`, "", "n"},
		{"wrong type response", `{"response":123,"note":"n"}`, "", "n"},
		{"wrong type note", `{"response":"hi","note":{"x":1}}`, "hi", ""},
		{"case insensitive", `{"RESPONSE":"hi","Note":"n"}`, "hi", "n"},
		{"no keys", `{"foo":"bar"}`, `{"foo":"bar"}`, ""},
		{"not json object", `["a","b"]`, `["a","b"]`, ""},
		{"invalid json", `{"response":`, `{"response":`, ""},
		{"over in response", `{"response":"Over"}`, "Over", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, note, _ := parseAgentResponse(tc.in)
			if text != tc.wantText || note != tc.wantNote {
				t.Errorf("parseAgentResponse(%q) = (%q,%q), want (%q,%q)", tc.in, text, note, tc.wantText, tc.wantNote)
			}
		})
	}
}

// issue#9: ターンベースの要求でもnoteが所有者へ届き、公開応答から漏れないこと。
func TestRequestToAgentParsesExtendedResponse(t *testing.T) {
	srv, srvCh := newWSServer(t)
	obs := &trackingObserver{}
	agent, _ := newTestAgent(t, srv, srvCh, 1, "a1", model.R_VILLAGER, func(reqType string) (string, bool) {
		if reqType == "TALK" {
			return `{"response":"hello","note":"for-owner"}`, true
		}
		return "", false
	})
	g := newTestGame([]*model.Agent{agent}, nil, nil, obs)

	text, err := g.requestToAgent(agent, model.R_TALK)
	if err != nil {
		t.Fatalf("リクエストが失敗しました: %v", err)
	}
	if text != "hello" {
		t.Errorf("responseフィールドの本文が返る必要があります: %q", text)
	}
	msgs := obs.sortedOwnerMessages()
	if len(msgs) != 1 || msgs[0] != "for-owner" {
		t.Errorf("所有者へのnoteが届く必要があります: %v", msgs)
	}
}

// issue#14: TALKには囁き履歴が入らないため、囁きの既読位置は進まないこと。
func TestMinimizeAdvancesOnlySentHistory(t *testing.T) {
	srv, srvCh := newWSServer(t)
	obs := &trackingObserver{}
	// 囁き履歴は人狼にしか配らないため、人狼で検証する
	agent, _ := newTestAgent(t, srv, srvCh, 1, "a1", model.R_WEREWOLF, func(reqType string) (string, bool) {
		if reqType == "TALK" {
			return "hi", true
		}
		return "", false
	})
	g := newTestGame([]*model.Agent{agent}, nil, nil, obs)
	gs := g.getCurrentGameStatus()
	gs.Talks = []model.Talk{{Idx: 0, Day: 0, Agent: *agent, Text: "old"}}
	gs.Whispers = []model.Talk{{Idx: 0, Day: 0, Agent: *agent, Text: "whisper"}}

	if _, err := g.requestToAgent(agent, model.R_TALK); err != nil {
		t.Fatalf("リクエストが失敗しました: %v", err)
	}
	if g.lastTalkIdxMap[agent] != 1 {
		t.Errorf("送信したトーク履歴の分だけ位置が進む必要があります: %d", g.lastTalkIdxMap[agent])
	}
	if g.lastWhisperIdxMap[agent] != 0 {
		t.Errorf("パケットに含まれない囁き履歴の位置が進んではいけません: %d", g.lastWhisperIdxMap[agent])
	}
}

// issue#9: freeformでも拡張応答を解析し、noteは公開されず所有者へ届くこと。
// 発言拒否された応答のnoteも届き、responseの中のOverでリスナーが終了すること。
func TestFreeformExtendedResponse(t *testing.T) {
	srv, srvCh := newWSServer(t)
	obs := &trackingObserver{}
	duration := 800
	// agent2は何も送らず終了はctxのタイムアウトに任せる。
	// agent1だけにして送信順=処理順を確定させる
	agent1, client1 := newTestAgent(t, srv, srvCh, 1, "a1", model.R_VILLAGER, nil)
	agent2, _ := newTestAgent(t, srv, srvCh, 2, "a2", model.R_VILLAGER, nil)
	agents := []*model.Agent{agent1, agent2}
	g := newTestGame(agents, nil, nil, obs)

	setting := &model.Setting{AgentCount: 2}
	setting.Talk.TalkSetting.Duration = &duration
	setting.Talk.TalkSetting.MaxCount.PerAgent = 1
	setting.Talk.TalkSetting.MaxCount.PerDay = 10
	g.setting = model.NewSettingView(setting)

	s := newCommunicationSession(g, model.R_TALK, agents)
	done := make(chan struct{})
	go func() {
		s.runFreeform()
		close(done)
	}()

	send := func(c *websocket.Conn, msg string) {
		if err := c.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
			t.Errorf("送信に失敗しました: %v", err)
		}
	}
	// 空response + note → 発言にならずnoteだけ届く
	send(client1, `{"response":"","note":"empty-note"}`)
	send(client1, `{"response":"hello","note":"n1"}`)
	// 残り発言回数0で拒否される応答のnoteも届く
	send(client1, `{"response":"again","note":"n2"}`)
	// responseの中のOverでもリスナーは終了する
	send(client1, `{"response":"Over","note":"n3"}`)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("freeformセッションが終了しませんでした")
	}

	msgs := obs.sortedOwnerMessages()
	want := []string{"empty-note", "n1", "n2", "n3"}
	if len(msgs) != len(want) {
		t.Fatalf("所有者へのnoteの数が違います: %v", msgs)
	}
	for i := range want {
		if msgs[i] != want[i] {
			t.Fatalf("所有者へのnoteが違います: %v", msgs)
		}
	}

	// noteを含むJSON全体が発言として公開されていないこと
	for _, talk := range g.getCurrentGameStatus().Talks {
		if strings.Contains(talk.Text, "note") || strings.Contains(talk.Text, "{") {
			t.Errorf("noteが公開発言に漏れています: %q", talk.Text)
		}
	}
	// 空responseは発言を生成しない。hello + Over の計2件
	talks := g.getCurrentGameStatus().Talks
	if len(talks) != 2 {
		t.Fatalf("発言数は2件のはずです: %v", talks)
	}
	if talks[0].Text != "hello" || talks[1].Text != model.T_OVER {
		t.Errorf("発言内容が違います: %v", talks)
	}
}

// issue#6: 切り詰め後の本文からコストを計算するため、残り文字数が負にならずpanicしないこと。
func TestProcessTextChargesCostFromTrimmedText(t *testing.T) {
	agent := &model.Agent{Idx: 1, GameName: "Agent[01]"}
	other := &model.Agent{Idx: 2, GameName: "Agent[02]"}
	ts := &model.TalkSetting{}
	ts.MaxLength.CountInWord = ptr(false)
	ts.MaxLength.CountSpaces = ptr(true)
	ts.MaxLength.BaseLength = ptr(3)
	ts.MaxLength.MentionLength = ptr(5)
	ts.MaxLength.PerAgent = ptr(0)
	s := &CommunicationSession{
		game:            &Game{id: "test", agents: []*model.Agent{agent, other}},
		talkSetting:     ts,
		remainCountMap:  map[*model.Agent]int{agent: 10, other: 10},
		remainLengthMap: map[*model.Agent]int{agent: 0, other: 0},
		remainSkipMap:   map[*model.Agent]int{agent: 3, other: 3},
	}
	// 旧実装は切り詰め前の本文からコストを計算し残り文字数が負になり、
	// 3回目のprocessTextで負のスライス境界によりpanicしていた
	for i := range 3 {
		got := s.processText(agent, "abcdefgh @Agent[02] hello")
		_ = got
		if s.remainLengthMap[agent] < 0 {
			t.Fatalf("%d回目で残り文字数が負になりました: %d", i+1, s.remainLengthMap[agent])
		}
	}
}

// issue#6: ゲーム進行中のpanicがそのゲームに閉じ込められ、終了処理まで行われること。
func TestStartRecoversPanic(t *testing.T) {
	// ConnectionがnilのエージェントはSendPacket内でpanicする
	agent := &model.Agent{Idx: 1, GameName: "Agent[01]", Role: model.R_VILLAGER}
	obs := &trackingObserver{}
	g := newTestGame([]*model.Agent{agent},
		[]model.Phase{{Name: "d", Actions: []string{}}},
		[]model.Phase{{Name: "n", Actions: []string{}}},
		obs)

	winSide := g.Start()
	if winSide != model.T_NONE {
		t.Errorf("panic時はT_NONEが返る必要があります: %v", winSide)
	}
	if !g.IsFinished() {
		t.Error("panic後もisFinishedが立つ必要があります")
	}
	if obs.gameEndWinSide == nil || *obs.gameEndWinSide != model.T_NONE {
		t.Error("panic後もOnGameEndが呼ばれる必要があります")
	}
}

// issue#15: 昼セクションで決着がついた場合、夜セクションは実行されないこと。
func TestNightSkippedWhenDayFinishes(t *testing.T) {
	srv, srvCh := newWSServer(t)
	obs := &trackingObserver{}
	a1, _ := newTestAgent(t, srv, srvCh, 1, "a1", model.R_VILLAGER, nil)
	a2, _ := newTestAgent(t, srv, srvCh, 2, "a2", model.R_VILLAGER, nil)
	// 村人のみなので昼の終了判定で人狼0→村人勝利が決まる
	g := newTestGame([]*model.Agent{a1, a2},
		[]model.Phase{{Name: "day1", Actions: []string{}}},
		[]model.Phase{{Name: "night1", Actions: []string{"divine"}}},
		obs)

	winSide := g.Start()
	if winSide != model.T_VILLAGER {
		t.Errorf("村人勝利が返る必要があります: %v", winSide)
	}
	if got := obs.publicPhaseCount(model.PublicPhaseNight); got != 0 {
		t.Errorf("昼で決着後に夜フェーズが実行されています: %d回", got)
	}
	if g.currentDay != 1 {
		t.Errorf("FINISHにその日の情報を載せるため日付は進む必要があります: %d", g.currentDay)
	}
}

// issue#8: エラー状態の人狼も投票で追放でき、市民陣営が勝てること。
func TestErroredWerewolfCanBeExecuted(t *testing.T) {
	srv, srvCh := newWSServer(t)
	voteWolf := func(reqType string) (string, bool) {
		return "Agent[01]", reqType == "VOTE"
	}
	wolf, _ := newTestAgent(t, srv, srvCh, 1, "w", model.R_WEREWOLF, nil)
	v1, _ := newTestAgent(t, srv, srvCh, 2, "a", model.R_VILLAGER, voteWolf)
	v2, _ := newTestAgent(t, srv, srvCh, 3, "b", model.R_VILLAGER, voteWolf)
	g := newTestGame([]*model.Agent{wolf, v1, v2}, nil, nil, &trackingObserver{})
	setting := &model.Setting{AgentCount: 3}
	setting.Vote.MaxCount = 1
	g.setting = model.NewSettingView(setting)

	wolf.HasError = true
	if !g.isAlive(wolf) {
		t.Fatal("エラー状態になっただけで死亡扱いになってはいけません")
	}
	g.doExecution()
	if g.isAlive(wolf) || g.getCurrentGameStatus().ExecutedAgent != wolf {
		t.Fatal("エラー状態の人狼が追放される必要があります")
	}
	if !g.shouldFinish() || g.winSide != model.T_VILLAGER {
		t.Errorf("市民陣営の勝利になる必要があります: %v", g.winSide)
	}
}

// 襲撃投票の内訳は人狼以外に渡さないこと。
func TestAttackVoteListIsVisibleOnlyToWerewolf(t *testing.T) {
	wolf := &model.Agent{Idx: 1, GameName: "Agent[01]", Role: model.R_WEREWOLF}
	villager := &model.Agent{Idx: 2, GameName: "Agent[02]", Role: model.R_VILLAGER}
	g := newTestGame([]*model.Agent{wolf, villager}, nil, nil, &trackingObserver{})
	g.setting = model.NewSettingView(&model.Setting{VoteVisibility: true})
	g.getCurrentGameStatus().AttackVotes = []model.Vote{{Agent: *wolf, Target: *villager}}
	next := g.getCurrentGameStatus().NextDay()
	g.gameStatuses[1] = &next
	g.currentDay = 1

	if got := g.buildInfo(villager).AttackVoteList; got != nil {
		t.Errorf("村人に襲撃投票が漏れています: %v", got)
	}
	if got := g.buildInfo(wolf).AttackVoteList; len(got) != 1 {
		t.Errorf("人狼には襲撃投票が届く必要があります: %v", got)
	}
}

// issue#14: 応答がタイムアウトしても送信済みの履歴を再送しないこと。
func TestHistoryIsNotResentAfterResponseTimeout(t *testing.T) {
	srv, srvCh := newWSServer(t)
	agent, _ := newTestAgent(t, srv, srvCh, 1, "a1", model.R_VILLAGER, func(reqType string) (string, bool) {
		return "a1", reqType == "NAME"
	})
	g := newTestGame([]*model.Agent{agent}, nil, nil, &trackingObserver{})
	cfg := model.Config{}
	cfg.Server.Timeout.Action = 50 * time.Millisecond
	cfg.Server.Timeout.Response = 2 * time.Second
	g.ruleset = model.NewRulesetView(cfg)
	g.getCurrentGameStatus().Talks = []model.Talk{{Agent: *agent, Text: "old"}}

	if _, err := g.requestToAgent(agent, model.R_TALK); err == nil {
		t.Fatal("応答のタイムアウトがエラーになる必要があります")
	}
	if agent.HasError {
		t.Fatal("NAMEへ応答したエージェントは継続できる必要があります")
	}
	if g.lastTalkIdxMap[agent] != 1 {
		t.Errorf("送信済みの履歴は既読になる必要があります: %d", g.lastTalkIdxMap[agent])
	}
}

// issue#40: 空の応答がOverに置換された後は、同じフェーズ内でそのエージェントに
// 再度TALKが送られないこと。
func TestTurnBasedDoesNotReaskAfterEmptyTalk(t *testing.T) {
	srv, srvCh := newWSServer(t)
	var mu sync.Mutex
	talkCount := 0
	a1, _ := newTestAgent(t, srv, srvCh, 1, "a1", model.R_VILLAGER, func(reqType string) (string, bool) {
		if reqType == "TALK" {
			mu.Lock()
			talkCount++
			mu.Unlock()
			return "", true
		}
		return "", false
	})
	// もう1人は継続して発言するため、全員終了によるループ打ち切りにはならない
	a2, _ := newTestAgent(t, srv, srvCh, 2, "a2", model.R_VILLAGER, func(reqType string) (string, bool) {
		return "hi", reqType == "TALK"
	})
	agents := []*model.Agent{a1, a2}
	g := newTestGame(agents, nil, nil, &trackingObserver{})
	setting := &model.Setting{AgentCount: 2}
	setting.Talk.MaxCount.PerAgent = 3
	setting.Talk.MaxCount.PerDay = 3
	g.setting = model.NewSettingView(setting)

	s := newCommunicationSession(g, model.R_TALK, agents)
	s.runTurnBased()
	s.cleanup()

	mu.Lock()
	defer mu.Unlock()
	if talkCount != 1 {
		t.Errorf("空応答でOverになったエージェントへのTALKは1回だけのはずです: %d", talkCount)
	}
}

func TestPublicExpression(t *testing.T) {
	for _, tt := range []struct {
		request     model.Request
		input, want string
	}{
		{model.R_TALK, `{"response":"こんにちは","expression":"smile"}`, "smile"},
		{model.R_TALK, `{"response":"Over","expression":"smile"}`, ""},
		{model.R_TALK, `{"response":"こんにちは","expression":"nope"}`, ""},
		{model.R_TALK, `{"response":"こんにちは","expression":123}`, ""},
		{model.R_WHISPER, `{"response":"相談","expression":"think"}`, ""},
		{model.R_VOTE, `{"response":"アリス","expression":"doubt"}`, ""},
	} {
		text, _, expression := parseAgentResponse(tt.input)
		talk := model.Talk{Text: text}
		talk.SetExpression(tt.request, expression)
		if talk.Expression != tt.want {
			t.Fatalf("%s %s: 表情=%q, 期待値=%q", tt.request, tt.input, talk.Expression, tt.want)
		}
	}
}
