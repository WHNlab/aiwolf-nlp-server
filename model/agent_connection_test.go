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

// dialTestAgent は httptest サーバへ WebSocket 接続し、NAME 応答まで済ませた
// クライアント側 conn と、対応する Connection・Agent を返す。
func dialTestAgent(t *testing.T, name string) (*websocket.Conn, *Connection, *Agent) {
	t.Helper()
	connCh := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- c
	}))
	t.Cleanup(srv.Close)

	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("接続に失敗しました: %v", err)
	}
	t.Cleanup(func() { client.Close() })

	done := make(chan struct{})
	var conn *Connection
	var connErr error
	go func() {
		defer close(done)
		serverConn := <-connCh
		header := http.Header{}
		conn, connErr = NewConnection(serverConn, &header)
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
	return client, conn, NewAgent(0, R_VILLAGER, *conn)
}

func waitForMsgChan(t *testing.T, a *Agent, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(a.msgChan) >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("メッセージがバッファに届きませんでした: want=%d got=%d", want, len(a.msgChan))
}

// Issue #10: 前のリクエスト宛の遅延メッセージが次の応答として誤読されないこと。
func TestSendPacketDrainsStaleMessage(t *testing.T) {
	client, _, agent := dialTestAgent(t, "teamA")
	if err := client.WriteMessage(websocket.TextMessage, []byte("STALE")); err != nil {
		t.Fatalf("送信に失敗しました: %v", err)
	}
	waitForMsgChan(t, agent, 1)

	go func() {
		_, _, err := client.ReadMessage()
		if err != nil {
			return
		}
		client.WriteMessage(websocket.TextMessage, []byte("FRESH"))
	}()

	resp, err := agent.SendPacket(Packet{Request: &R_TALK}, 2*time.Second, 2*time.Second, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("SendPacketが失敗しました: %v", err)
	}
	if resp != "FRESH" {
		t.Fatalf("古いメッセージが応答として使われました: %q", resp)
	}
	if agent.HasError {
		t.Fatal("HasError が立っています")
	}
}

// Issue #42: 異常切断(1006相当)でも応答タイムアウトを待たずに切断を検出すること。
func TestSendPacketDetectsAbnormalClose(t *testing.T) {
	client, conn, agent := dialTestAgent(t, "teamA")
	if err := client.UnderlyingConn().Close(); err != nil {
		t.Fatalf("切断に失敗しました: %v", err)
	}
	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("done が閉じませんでした")
	}
	if conn.ReadErr() == nil {
		t.Fatal("終端エラーが記録されていません")
	}

	start := time.Now()
	_, err := agent.SendPacket(Packet{Request: &R_TALK}, 30*time.Second, 30*time.Second, 5*time.Second)
	if err == nil {
		t.Fatal("エラーが返りませんでした")
	}
	if !agent.HasError {
		t.Fatal("HasError が立っていません")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("切断の検出に時間がかかりすぎました: %v", elapsed)
	}
}

// Issue #12: NAME確認で先に届いた遅延応答を名前と誤認せず、期限まで正しい名前を待つこと。
func TestSendPacketNameCheckWaitsForRealName(t *testing.T) {
	client, _, agent := dialTestAgent(t, "teamA")
	go func() {
		if _, _, err := client.ReadMessage(); err != nil { // 要求パケット(応答しない)
			return
		}
		if _, _, err := client.ReadMessage(); err != nil { // NAMEリクエスト
			return
		}
		// 遅れて届いた応答のあとに正しい名前を送る
		client.WriteMessage(websocket.TextMessage, []byte("LATE_TALK"))
		client.WriteMessage(websocket.TextMessage, []byte("teamA\n"))
	}()

	_, err := agent.SendPacket(Packet{Request: &R_TALK}, 100*time.Millisecond, time.Second, 50*time.Millisecond)
	if err == nil {
		t.Fatal("タイムアウトのエラーが返りませんでした")
	}
	if agent.HasError {
		t.Fatal("正しい名前に応答したのに HasError が立ちました")
	}
}

// Issue #12: NAME確認が responseTimeout を全体の期限とし、期限切れで失格になること。
func TestSendPacketNameCheckOverallDeadline(t *testing.T) {
	client, _, agent := dialTestAgent(t, "teamA")
	go func() {
		if _, _, err := client.ReadMessage(); err != nil {
			return
		}
		if _, _, err := client.ReadMessage(); err != nil {
			return
		}
		// 一致しない本文だけを送り続ける
		for i := 0; i < 30; i++ {
			if client.WriteMessage(websocket.TextMessage, []byte("NOT_NAME")) != nil {
				return
			}
			time.Sleep(80 * time.Millisecond)
		}
	}()

	start := time.Now()
	_, err := agent.SendPacket(Packet{Request: &R_TALK}, 100*time.Millisecond, 400*time.Millisecond, 50*time.Millisecond)
	if err == nil {
		t.Fatal("エラーが返りませんでした")
	}
	if !agent.HasError {
		t.Fatal("期限切れなのに HasError が立っていません")
	}
	if elapsed := time.Since(start); elapsed < 350*time.Millisecond || elapsed > 1500*time.Millisecond {
		t.Fatalf("メッセージごとに期限を延長せず全体期限で打ち切るべきです: %v", elapsed)
	}
}

// Issue #43: 受信キューが満杯でも読み取り goroutine が滞留せず接続が閉じられること。
func TestReadLoopDisconnectsOnFullQueue(t *testing.T) {
	client, conn, agent := dialTestAgent(t, "teamA")
	for i := 0; i < 150; i++ {
		if err := client.WriteMessage(websocket.TextMessage, []byte("x")); err != nil {
			break
		}
	}
	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("読み取り goroutine が終了しませんでした")
	}
	if !errors.Is(conn.ReadErr(), errMessageQueueFull) {
		t.Fatalf("終端エラーが期待と違います: %v", conn.ReadErr())
	}
	if !errors.Is(agent.TerminalError(), errMessageQueueFull) {
		t.Fatalf("Agent の終端エラーが期待と違います: %v", agent.TerminalError())
	}
}
