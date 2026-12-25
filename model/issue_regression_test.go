package model

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// dialWSPair はhttptestサーバとクライアントのWebSocket接続ペアを作る。
// server側の接続はNewConnectionの対象、client側はテスト用のエージェント役。
func dialWSPair(t *testing.T) (client *websocket.Conn, server *websocket.Conn) {
	t.Helper()
	upgrader := websocket.Upgrader{}
	srvCh := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		srvCh <- c
	}))
	t.Cleanup(srv.Close)

	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("WebSocket接続に失敗しました: %v", err)
	}
	t.Cleanup(func() { client.Close() })

	select {
	case server = <-srvCh:
	case <-time.After(2 * time.Second):
		t.Fatal("サーバ側接続の受け入れがタイムアウトしました")
	}
	t.Cleanup(func() { server.Close() })
	return client, server
}

// handshakeAsClient はクライアント側でNAME応答を返し、NewConnectionを完了させる。
func handshakeAsClient(t *testing.T, client *websocket.Conn, name string) {
	t.Helper()
	if _, _, err := client.ReadMessage(); err != nil {
		t.Fatalf("NAMEリクエストの受信に失敗しました: %v", err)
	}
	if err := client.WriteMessage(websocket.TextMessage, []byte(name)); err != nil {
		t.Fatalf("NAME応答の送信に失敗しました: %v", err)
	}
}

// newTestConnection はクライアントnameを返すNewConnectionを生成する。
// clientDoneがtrueの場合、ハンドシェイク後もクライアントが読み続けてPingへ応答する。
func newTestConnection(t *testing.T, name string, keepReading bool) (*Connection, *websocket.Conn) {
	t.Helper()
	client, server := dialWSPair(t)
	connCh := make(chan *Connection, 1)
	errCh := make(chan error, 1)
	go func() {
		c, err := NewConnection(server, nil)
		if err != nil {
			errCh <- err
			return
		}
		connCh <- c
	}()
	handshakeAsClient(t, client, name)
	var conn *Connection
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
	return conn, client
}

// issue#8: HasError等の可変フィールドが変化してもStatusMapのキーが死なないこと。
func TestStatusMapSurvivesAgentMutation(t *testing.T) {
	agents := []*Agent{
		{Idx: 1, GameName: "Agent[01]"},
		{Idx: 2, GameName: "Agent[02]"},
	}
	gs := NewInitializeGameStatus(agents)

	// 値コピーのキーならHasError変化で参照できなくなる
	agents[0].HasError = true
	if gs.StatusMap[agents[0]] != S_ALIVE {
		t.Error("エージェントのフィールド変化後もStatusMapが参照できる必要があります")
	}
	if gs.StatusMap[agents[1]] != S_ALIVE {
		t.Error("他エージェントのStatusMapが壊れています")
	}
}

// issue#11: 書き込み期限が設定されること。期限を過去にすると書き込みは必ず失敗する。
func TestWriteDeadlineAppliedToConnectionNameRequest(t *testing.T) {
	old := WriteTimeout
	WriteTimeout = -time.Second
	t.Cleanup(func() { WriteTimeout = old })

	_, server := dialWSPair(t)
	if _, err := NewConnection(server, nil); err == nil {
		t.Error("書き込み期限切れでもNAME送信が失敗する必要があります")
	}
}

func TestWriteDeadlineMarksAgentError(t *testing.T) {
	conn, _ := newTestConnection(t, "team1", false)

	old := WriteTimeout
	WriteTimeout = -time.Second
	t.Cleanup(func() { WriteTimeout = old })

	agent := NewAgent(1, R_VILLAGER, *conn)
	packet := Packet{Request: &R_TALK_PHASE_START}
	if _, err := agent.SendPacket(packet, time.Second, time.Second, time.Second); err == nil {
		t.Fatal("期限切れの書き込みが失敗する必要があります")
	}
	if !agent.HasError {
		t.Error("書き込み失敗時にHasErrorが立つ必要があります")
	}
}

// closeAndWait は接続を閉じ、読み取りgoroutineの終了を待つ。
// Pongハンドラ等での変数参照より後になるよう、変数を戻す前に必ず呼ぶ。
func closeAndWait(t *testing.T, conn *Connection, client *websocket.Conn) {
	t.Helper()
	client.Close()
	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Error("接続の終了を待てませんでした")
	}
}

// issue#26: 待機中にPingへ応答しない接続はread期限で切断される。
func TestWaitingConnectionIgnoringPingIsDroppable(t *testing.T) {
	oldPing, oldPong := PingInterval, PongTimeout
	PingInterval, PongTimeout = 20*time.Millisecond, 60*time.Millisecond
	t.Cleanup(func() { PingInterval, PongTimeout = oldPing, oldPong })

	// ハンドシェイク後に読み取りを止めるクライアントはPongを返さない
	conn, client := newTestConnection(t, "team1", false)

	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Pingに応答しない待機中の接続が切断される必要があります")
	}
	closeAndWait(t, conn, client)
}

// issue#26: Pongを返す待機中の接続は切断されない。
func TestWaitingConnectionRespondingPongSurvives(t *testing.T) {
	oldPing, oldPong := PingInterval, PongTimeout
	PingInterval, PongTimeout = 20*time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() { PingInterval, PongTimeout = oldPing, oldPong })

	conn, client := newTestConnection(t, "team1", true)

	select {
	case <-conn.Done():
		t.Fatal("Pongを返す接続が切断されてはいけません")
	case <-time.After(300 * time.Millisecond):
	}
	closeAndWait(t, conn, client)
}

// issue#26: ゲーム開始でPing監視とread期限が解除され、
// Pingに応答しないエージェントでも接続が生き続ける。
func TestInGameConnectionWithoutPongIsKept(t *testing.T) {
	oldPing, oldPong := PingInterval, PongTimeout
	PingInterval, PongTimeout = 20*time.Millisecond, 60*time.Millisecond
	t.Cleanup(func() { PingInterval, PongTimeout = oldPing, oldPong })

	conn, client := newTestConnection(t, "team1", false)
	_ = NewAgent(1, R_VILLAGER, *conn)

	select {
	case <-conn.Done():
		t.Fatal("ゲーム中の接続がPing無応答で切断されてはいけません")
	case <-time.After(300 * time.Millisecond):
	}

	// ゲーム中のメッセージも引き続き読めること
	if err := client.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		t.Fatalf("メッセージ送信に失敗しました: %v", err)
	}
	closeAndWait(t, conn, client)
}

// issue#79: プロフィール説明文の項目順が生成のたびに変わらないこと。
func TestNewAgentWithProfileDeterministicEncodingOrder(t *testing.T) {
	conn, client := newTestConnection(t, "team1", false)
	profile := Profile{
		Name: "bot1",
		Arguments: map[string]string{
			"key1": "v1", "key2": "v2", "key3": "v3", "key4": "v4",
			"key5": "v5", "key6": "v6", "key7": "v7", "key8": "v8",
		},
	}
	encoding := map[string]string{
		"key1": "A", "key2": "B", "key3": "C", "key4": "D",
		"key5": "E", "key6": "F", "key7": "G", "key8": "H",
	}
	want := "A: v1\nB: v2\nC: v3\nD: v4\nE: v5\nF: v6\nG: v7\nH: v8"
	for i := range 30 {
		a := NewAgentWithProfile(i+1, R_VILLAGER, *conn, profile, encoding)
		if a.ProfileDescription == nil {
			t.Fatal("説明文が生成されていません")
		}
		if *a.ProfileDescription != want {
			t.Fatalf("キーのソート順で組み立てられる必要があります: %q", *a.ProfileDescription)
		}
	}
	closeAndWait(t, conn, client)
}

// issue#28: 末尾の数字だけのNAMEはチーム名が空になり拒否される。
func TestEmptyTeamNameRejected(t *testing.T) {
	client, server := dialWSPair(t)
	errCh := make(chan error, 1)
	go func() {
		_, err := NewConnection(server, nil)
		errCh <- err
	}()
	handshakeAsClient(t, client, "12345")

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrEmptyTeamName) {
			t.Fatalf("ErrEmptyTeamNameが返る必要があります: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("接続確立がタイムアウトしました")
	}
}
