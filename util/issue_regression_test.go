package util

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/gorilla/websocket"
)

// newTestConnection はNAME応答を済ませた実在のWebSocket接続を作る。
// 手組みのConnectionではConnがnilでNewAgent内のRemoteAddrがpanicするため実物を使う。
func newTestConnection(t *testing.T, srv *httptest.Server, srvCh chan *websocket.Conn, name string) model.Connection {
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
	select {
	case conn := <-connCh:
		return *conn
	case err := <-errCh:
		t.Fatalf("接続の確立に失敗しました: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("接続の確立がタイムアウトしました")
	}
	return model.Connection{}
}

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

// issue#6: 残り文字数が負でもpanicせず空文字を返すこと。
func TestTrimLengthNonPositiveReturnsEmpty(t *testing.T) {
	for _, length := range []int{0, -1, -100} {
		if got := TrimLength("hello", length, false, true); got != "" {
			t.Errorf("length=%d では空文字を返す必要があります: %q", length, got)
		}
		if got := TrimLength("a b c", length, true, false); got != "" {
			t.Errorf("単語数ベースでも空文字を返す必要があります: %q", got)
		}
	}
}

// issue#39: 空白を数えない切り詰めでも0以下の上限で空文字を返すこと。
func TestTrimByNonSpaceCountBoundaries(t *testing.T) {
	for _, n := range []int{0, -1, -100} {
		if got := trimByNonSpaceCount("a b c", n); got != "" {
			t.Errorf("上限%dでは空文字を返す必要があります: %q", n, got)
		}
	}
	if got := trimByNonSpaceCount("a b c", 1); got != "a" {
		t.Errorf("空白を除く1文字で切れる必要があります: %q", got)
	}
	if got := trimByNonSpaceCount("a b c", 3); got != "a b c" {
		t.Errorf("空白を除く3文字までは保持する必要があります: %q", got)
	}
	// TrimLength経由でも同様に振る舞うこと
	if got := TrimLength("a b c", 0, false, false); got != "" {
		t.Errorf("count_spaces:falseでも空文字を返す必要があります: %q", got)
	}
	if got := TrimLength("a b c", 2, false, false); got != "a b" {
		t.Errorf("count_spaces:falseで空白を除く2文字で切れる必要があります: %q", got)
	}
}

// issue#13: 役職の割り当て位置が偏らないこと。
// マップ走査順に任せると位置と役職に偏りが出るため、明示シャッフルを検証する。
func TestCreateAgentsRoleDistributionIsUniform(t *testing.T) {
	srv, srvCh := newWSServer(t)
	const trials = 300
	conns := make([]model.Connection, 5)
	for i := range conns {
		conns[i] = newTestConnection(t, srv, srvCh, fmt.Sprintf("c%d", i+1))
	}
	roles := map[model.Role]int{model.R_WEREWOLF: 1, model.R_VILLAGER: 4}

	werewolfAtFirst := 0
	positions := make(map[int]bool)
	for range trials {
		agents := CreateAgents(conns, roles)
		var wwIdx = -1
		roleCount := make(map[model.Role]int)
		for _, a := range agents {
			roleCount[a.Role]++
			if a.Role == model.R_WEREWOLF {
				wwIdx = a.Idx
			}
		}
		if roleCount[model.R_WEREWOLF] != 1 || roleCount[model.R_VILLAGER] != 4 {
			t.Fatal("役職の人数構成が保存される必要があります")
		}
		positions[wwIdx] = true
		if wwIdx == 1 {
			werewolfAtFirst++
		}
	}
	if len(positions) < 3 {
		t.Errorf("人狼の位置が偏っています: %v", positions)
	}
	// 期待値60・標準偏差約7に対し±4.5σ程度の帯。マップ走査順の割り当て（約110）は帯外になる
	if werewolfAtFirst < 28 || werewolfAtFirst > 92 {
		t.Errorf("先頭位置への人狼配置が偏っています: %d/%d", werewolfAtFirst, trials)
	}
}

// issue#13: 役職別接続の番号付けが役職で連番にならず、接続→役職対応は保たれること。
func TestCreateAgentsWithRoleShufflesIndices(t *testing.T) {
	srv, srvCh := newWSServer(t)
	conns := make(map[model.Role][]model.Connection, 2)
	conns[model.R_WEREWOLF] = []model.Connection{newTestConnection(t, srv, srvCh, "wolf1")}
	conns[model.R_VILLAGER] = []model.Connection{
		newTestConnection(t, srv, srvCh, "v1"),
		newTestConnection(t, srv, srvCh, "v2"),
		newTestConnection(t, srv, srvCh, "v3"),
	}

	seenIdx := make(map[int]bool)
	for range 200 {
		agents := CreateAgentsWithRole(conns)
		roleByName := make(map[string]model.Role)
		for _, a := range agents {
			roleByName[a.OriginalName] = a.Role
			if a.Role == model.R_WEREWOLF {
				seenIdx[a.Idx] = true
			}
		}
		// 対戦表で指定した接続→役職の対応は維持される必要がある
		if roleByName["wolf1"] != model.R_WEREWOLF {
			t.Fatal("人狼に指定した接続の役職が変わっています")
		}
		for _, name := range []string{"v1", "v2", "v3"} {
			if roleByName[name] != model.R_VILLAGER {
				t.Fatalf("村人に指定した接続の役職が変わっています: %s", name)
			}
		}
	}
	if len(seenIdx) < 2 {
		t.Errorf("役職ごとの連番でエージェント番号が推測できてしまいます: %v", seenIdx)
	}
}

// issue#8: 票数集計は値コピーのエージェントではなくIdxで比較し、
// 正規のエージェントポインタを返すこと。
func TestGetCandidatesByIdx(t *testing.T) {
	agents := []*model.Agent{
		{Idx: 1, GameName: "Agent[01]"},
		{Idx: 2, GameName: "Agent[02]"},
		{Idx: 3, GameName: "Agent[03]"},
	}
	votes := []model.Vote{
		{Agent: model.Agent{Idx: 1}, Target: model.Agent{Idx: 2}},
		{Agent: model.Agent{Idx: 3}, Target: model.Agent{Idx: 2}},
	}
	candidates := GetCandidates(votes, agents, func(model.Vote) bool { return true })
	if len(candidates) != 1 {
		t.Fatalf("候補は1件のはずです: %d", len(candidates))
	}
	if candidates[0] != agents[1] {
		t.Error("正規のエージェントポインタが返る必要があります")
	}
}
