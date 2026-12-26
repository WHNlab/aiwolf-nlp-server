package model

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// maxMessageSize は1メッセージの受信上限。transport 側でも同値以下の上限を
// 設定するため、ここで上書きしても相手の制限を緩めない。
const maxMessageSize = 64 * 1024

// errMessageQueueFull は受信キューが満杯のときの終端エラー。
var errMessageQueueFull = errors.New("受信メッセージのキューが満杯です")

// connError は atomic.Value に同じ型で入れるためのエラーの箱。
type connError struct{ err error }

// ErrEmptyTeamName はNAME応答から末尾の数字を除いた残りが空だった場合のエラー。
var ErrEmptyTeamName = errors.New("チーム名が空です")

// WriteTimeout はWebSocketへの書き込み1回あたりの期限。
// 内部テストで短縮できるようパッケージ変数にしてある。
var WriteTimeout = 10 * time.Second

// PingInterval / PongTimeout は待機中の半開き接続を検出するためのPing間隔と応答期限。
// 内部テストで短縮できるようパッケージ変数にしてある。
var PingInterval = 30 * time.Second
var PongTimeout = 75 * time.Second

// SeatContext はルーム参加席と接続を結びつけるメタ情報。
// Webモードの /ws?seat_token=... で接続したエージェントにのみ設定される。
type SeatContext struct {
	RoomID       string
	SeatID       string
	BotName      string
	KeyPhrase    string
	Inbox        *OwnerInbox
	ViewerURL    string
	OnDisconnect func() Responder `json:"-"`
}

// OwnerInbox は人間ユーザーからの助言を詰む箱。
// logic がパケット送信のタイミングで取り出して info.owner_messages へ同梱する。
// ポインタで共有することで、ゲーム側にルームの概念を持ち込まない。
type OwnerInbox struct {
	mu       sync.Mutex
	messages []string
}

func NewOwnerInbox() *OwnerInbox {
	return &OwnerInbox{}
}

func (b *OwnerInbox) Push(message string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, message)
}

func (b *OwnerInbox) Pending() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.messages)
}

// Drain は詰んでいるメッセージをすべて取り出し、箱を空にする。
func (b *OwnerInbox) Drain() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.messages) == 0 {
		return nil
	}
	out := b.messages
	b.messages = nil
	return out
}

type Connection struct {
	TeamName     string
	OriginalName string
	Conn         *websocket.Conn
	Header       *http.Header
	Seat         *SeatContext
	messages     chan AgentMessage
	done         chan struct{}
	ready        *atomic.Bool
	keepalive    *keepaliveState
	errVal       *atomic.Value
}

// keepaliveState は待機中のPing監視の状態。
// Connectionは値でコピーされて渡るため、実体はポインタで共有する。
type keepaliveState struct {
	mu      sync.Mutex
	stopped bool
	stop    chan struct{}
}

// Done は待機中も含め、WebSocket の読み取りが終了したことを通知する。
func (c *Connection) Done() <-chan struct{} {
	return c.done
}

// ReadErr は読み取り goroutine の終端エラーを返す。Done が閉じたあとに有効。
func (c *Connection) ReadErr() error {
	if c.errVal == nil {
		return nil
	}
	if v := c.errVal.Load(); v != nil {
		return v.(connError).err
	}
	return nil
}

func NewConnection(conn *websocket.Conn, header *http.Header) (*Connection, error) {
	return newConnection(conn, header, false)
}

// NewRoomConnection はWeb席では末尾の数字も含めたNAMEをチーム名・Bot名にする。
func NewRoomConnection(conn *websocket.Conn, header *http.Header) (*Connection, error) {
	return newConnection(conn, header, true)
}

func newConnection(conn *websocket.Conn, header *http.Header, webRoom bool) (*Connection, error) {
	req, err := json.Marshal(Packet{
		Request: &R_NAME,
	})
	if err != nil {
		slog.Error("NAMEパケットの作成に失敗しました", "error", err)
		return nil, err
	}
	if err := writeWithDeadline(conn, req); err != nil {
		slog.Error("NAMEパケットの送信に失敗しました", "error", err)
		return nil, err
	}
	slog.Info("NAMEパケットを送信しました", "remote_addr", conn.RemoteAddr().String())
	conn.SetReadLimit(maxMessageSize)
	_, res, err := conn.ReadMessage()
	if err != nil {
		slog.Error("NAMEリクエストの受信に失敗しました", "error", err)
		return nil, err
	}
	originalName := strings.TrimRight(string(res), "\n")
	teamName := strings.TrimRight(originalName, "1234567890")
	if webRoom {
		teamName, err = NormalizeBotName(originalName)
		if err != nil {
			return nil, err
		}
	} else if teamName == "" {
		// 末尾の数字だけの名前はチーム名が空になり、未登録枠のマッチと誤って一致するため拒否する
		return nil, ErrEmptyTeamName
	}
	connection := Connection{
		TeamName:     teamName,
		OriginalName: originalName,
		Conn:         conn,
		Header:       header,
		messages:     make(chan AgentMessage, 100),
		done:         make(chan struct{}),
		ready:        &atomic.Bool{},
		keepalive:    &keepaliveState{stop: make(chan struct{})},
		errVal:       &atomic.Value{},
	}
	// 待機中の半開き接続を検出するため、Pong期限つきで定期Pingを送る。
	// 思考中はPongを返せない同期型エージェントがいるため、ゲーム開始時にこの監視は外す。
	pongTimeout := PongTimeout
	conn.SetReadDeadline(time.Now().Add(pongTimeout))
	conn.SetPongHandler(func(string) error {
		connection.keepalive.mu.Lock()
		defer connection.keepalive.mu.Unlock()
		if connection.keepalive.stopped {
			return nil
		}
		return conn.SetReadDeadline(time.Now().Add(pongTimeout))
	})
	// 開始待ちにも Ping を読み、Pong を返す。ゲーム開始後も同じ読み手を使う。
	go connection.readMessages()
	// PingIntervalはgoroutine内で読むとテストの書き換えと競合するため、ここで読み渡す
	go connection.keepaliveLoop(PingInterval)
	slog.Info("クライアントが接続しました", "team_name", connection.TeamName, "original_name", connection.OriginalName, "remote_addr", conn.RemoteAddr().String())
	return &connection, nil
}

func (c *Connection) readMessages() {
	// 読み取り期限が切れてもTCP接続自体は残るため、相手にも切断を知らせる。
	defer c.Conn.Close()
	readLoop(c.Conn, c.ready, c.messages, c.errVal, c.done)
}

// readLoop は WebSocket の読み取りを担い、終了時に終端エラーを記録して done を閉じる。
// 本文はチャネルへ決してブロック送信しない。満杯ならプロトコル違反として切断し、
// goroutine の滞留と done 未クローズを防ぐ。
func readLoop(conn *websocket.Conn, ready *atomic.Bool, messages chan<- AgentMessage, errVal *atomic.Value, done chan struct{}) {
	defer close(done)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			errVal.Store(connError{err})
			return
		}
		// ゲーム開始前の本文は応答として扱わない。制御フレームは ReadMessage が処理する。
		if ready != nil && !ready.Load() {
			continue
		}
		select {
		case messages <- AgentMessage{Data: data}:
		default:
			errVal.Store(connError{errMessageQueueFull})
			slog.Warn("受信チャネルが満杯のため、プロトコル違反として接続を切断します", "remote_addr", conn.RemoteAddr().String())
			conn.Close()
			return
		}
	}
}

// keepaliveLoop は待機中の接続へ定期Pingを送る。接続切断かゲーム開始で終了する。
func (c *Connection) keepaliveLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := c.Conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(WriteTimeout)); err != nil {
				slog.Warn("Pingの送信に失敗しました", "remote_addr", c.Conn.RemoteAddr().String(), "error", err)
			}
		case <-c.done:
			return
		case <-c.keepalive.stop:
			return
		}
	}
}

// stopKeepalive はゲーム開始時にPing監視をやめて読み取り期限を解除する。
// 遅れて届くPongが期限を再設定しないよう、停止フラグと期限解除を同じmutexで行う。
func (c *Connection) stopKeepalive() {
	if c.keepalive == nil {
		return
	}
	c.keepalive.mu.Lock()
	defer c.keepalive.mu.Unlock()
	if c.keepalive.stopped {
		return
	}
	c.keepalive.stopped = true
	close(c.keepalive.stop)
	c.Conn.SetReadDeadline(time.Time{})
}

// writeWithDeadline はWebSocketへの全書き込みの出口。
// 相手が読み取りを止めても書き込みが戻らずゲーム全体を止めないよう、毎回期限を設定する。
func writeWithDeadline(conn *websocket.Conn, data []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(WriteTimeout)); err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, data)
}
