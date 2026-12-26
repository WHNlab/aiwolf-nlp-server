package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type AgentMessage struct {
	Data []byte
	Err  error
}

type Agent struct {
	Idx                int
	TeamName           string
	OriginalName       string
	GameName           string
	BotName            string
	Profile            *Profile
	ProfileDescription *string
	Role               Role
	Connection         *websocket.Conn
	HasError           bool
	KeyPhrase          string
	OwnerInbox         *OwnerInbox
	msgChan            chan AgentMessage
	done               <-chan struct{}
	errVal             *atomic.Value
}

// conn.Seat があれば席情報（キーフレーズ・助言の受信箱）をエージェントへ引き渡す。
func applySeatContext(a *Agent, conn Connection) {
	if conn.Seat == nil {
		return
	}
	a.KeyPhrase = conn.Seat.KeyPhrase
	a.OwnerInbox = conn.Seat.Inbox
	a.BotName = conn.Seat.BotName
}

func NewAgent(idx int, role Role, conn Connection) *Agent {
	agent := &Agent{
		Idx:                idx,
		TeamName:           conn.TeamName,
		OriginalName:       conn.OriginalName,
		GameName:           "Agent[" + fmt.Sprintf("%02d", idx) + "]",
		Profile:            nil,
		ProfileDescription: nil,
		Role:               role,
		Connection:         conn.Conn,
		HasError:           false,
	}
	applySeatContext(agent, conn)
	agent.startReader(conn)
	slog.Info("エージェントを作成しました", "idx", agent.Idx, "agent", agent.String(), "role", agent.Role, "connection", agent.Connection.RemoteAddr())
	return agent
}

func NewAgentWithProfile(idx int, role Role, conn Connection, profile Profile, encoding map[string]string) *Agent {
	// マップ走査順だと説明文の項目順が実行ごとに変わるため、キーをソートして組み立てる
	keys := make([]string, 0, len(encoding))
	for key := range encoding {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var builder strings.Builder
	for _, key := range keys {
		if val, ok := profile.Arguments[key]; ok {
			builder.WriteString(fmt.Sprintf("%s: %s\n", encoding[key], val))
		}
	}
	description := strings.TrimRight(builder.String(), "\n")

	agent := &Agent{
		Idx:                idx,
		TeamName:           conn.TeamName,
		OriginalName:       conn.OriginalName,
		GameName:           profile.Name,
		Profile:            &profile,
		ProfileDescription: &description,
		Role:               role,
		Connection:         conn.Conn,
		HasError:           false,
	}
	applySeatContext(agent, conn)
	agent.startReader(conn)
	slog.Info("エージェントを作成しました", "idx", agent.Idx, "agent", agent.String(), "profile", agent.ProfileDescription, "role", agent.Role, "connection", agent.Connection.RemoteAddr())
	return agent
}

func (a *Agent) startReader(conn Connection) {
	if conn.messages != nil {
		// 待機中から制御フレームを処理しているリーダーをゲームでも使う。
		a.msgChan = conn.messages
		a.done = conn.done
		a.errVal = conn.errVal
		conn.ready.Store(true)
		conn.stopKeepalive()
		return
	}
	a.msgChan = make(chan AgentMessage, 100)
	a.errVal = &atomic.Value{}
	done := make(chan struct{})
	a.done = done
	go readLoop(a.Connection, nil, a.msgChan, a.errVal, done)
}

func (a *Agent) ReadChannel() <-chan AgentMessage {
	// freeformモードなどで直接selectするためのチャネルを返す
	return a.msgChan
}

// Done は読み取り goroutine の終了を通知する。終端エラーは TerminalError で取得する。
func (a *Agent) Done() <-chan struct{} {
	return a.done
}

// TerminalError は読み取り goroutine の終端エラーを返す。Done が閉じたあとに有効。
func (a *Agent) TerminalError() error {
	if a.errVal == nil {
		return nil
	}
	if v := a.errVal.Load(); v != nil {
		return v.(connError).err
	}
	return nil
}

// errReceiveTimeout は応答待ちのタイムアウトを切断と区別するための印。
var errReceiveTimeout = errors.New("レスポンスの受信がタイムアウトしました")

func (a *Agent) receive(timeout time.Duration) ([]byte, error) {
	// 切断直前の正規応答を失わないよう、バッファ済みの本文を優先して返す
	select {
	case msg := <-a.msgChan:
		return msg.Data, nil
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case msg := <-a.msgChan:
		return msg.Data, nil
	case <-a.done:
		// done と同時に本文が届く場合があるため、切断前にバッファを再確認する
		select {
		case msg := <-a.msgChan:
			return msg.Data, nil
		default:
		}
		if err := a.TerminalError(); err != nil {
			return nil, err
		}
		return nil, errors.New("接続が切断されました")
	case <-timer.C:
		return nil, errReceiveTimeout
	}
}

func (a *Agent) DrainMessages() {
	for {
		select {
		case <-a.msgChan:
		default:
			return
		}
	}
}

func (a *Agent) SendPacket(packet Packet, actionTimeout, responseTimeout, acceptableTimeout time.Duration) (string, error) {
	if a.HasError {
		slog.Error("エージェントにエラーが発生しているため、リクエストを送信できません", "agent", a.String())
		return "", errors.New("エージェントにエラーが発生しているため、リクエストを送信できません")
	}
	req, err := json.Marshal(packet)
	if err != nil {
		slog.Error("パケットの作成に失敗しました", "error", err)
		a.HasError = true
		return "", err
	}
	if packet.Request.RequireResponse {
		// 余剰・遅延メッセージが応答として誤読されるのを防ぐため、送信直前に捨てる
		a.DrainMessages()
	}
	err = a.writeMessage(req)
	if err != nil {
		slog.Error("パケットの送信に失敗しました", "error", err)
		return "", err
	}
	slog.Info("パケットを送信しました", "agent", a.String(), "packet", packet)
	if packet.Request.RequireResponse {
		data, err := a.receive(actionTimeout + acceptableTimeout)
		if err == nil {
			response := strings.ReplaceAll(string(data), "\n", "")
			slog.Info("レスポンスを受信しました", "agent", a.String(), "response", response)
			return response, nil
		}
		// 読み取りエラーはクローズコードによらず切断とみなす。NAME確認はタイムアウト時のみ。
		if !errors.Is(err, errReceiveTimeout) {
			slog.Error("接続が切断されました", "agent", a.String(), "error", err)
			a.HasError = true
			return "", err
		}
		slog.Warn("レスポンスの受信に失敗したため、NAMEリクエストを送信します", "agent", a.String(), "error", err)
		nameReq, err := json.Marshal(Packet{Request: &R_NAME})
		if err != nil {
			slog.Error("NAMEパケットの作成に失敗しました", "error", err)
			a.HasError = true
			return "", err
		}
		err = a.writeMessage(nameReq)
		if err != nil {
			slog.Error("NAMEパケットの送信に失敗しました", "error", err)
			return "", err
		}
		slog.Info("NAMEパケットを送信しました", "agent", a.String())
		// responseTimeout を全体の期限とし、一致しない本文は読み捨てて正しい名前を待つ
		deadline := time.Now().Add(responseTimeout)
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				slog.Error("NAMEリクエストのレスポンス受信がタイムアウトしました", "agent", a.String())
				a.HasError = true
				return "", errors.New("NAMEリクエストのレスポンス受信がタイムアウトしました")
			}
			data, err := a.receive(remaining)
			if err != nil {
				slog.Error("NAMEリクエストのレスポンス受信に失敗しました", "agent", a.String(), "error", err)
				a.HasError = true
				return "", err
			}
			if strings.TrimRight(string(data), "\n") == a.OriginalName {
				slog.Info("NAMEリクエストのレスポンスを受信しました", "agent", a.String(), "response", string(data))
				return "", errors.New("リクエストのレスポンス受信がタイムアウトしました")
			}
			slog.Warn("NAMEリクエストのレスポンスと一致しない本文を読み捨てました", "agent", a.String(), "response", string(data))
		}
	}
	return "", nil
}

// writeMessage は期限付きで書き込む。失敗時はエージェントをエラー状態にし、
// 後続の送信を早く失敗させるため接続も閉じる。
func (a *Agent) writeMessage(data []byte) error {
	if err := writeWithDeadline(a.Connection, data); err != nil {
		a.HasError = true
		a.Connection.Close()
		return err
	}
	return nil
}

func (a *Agent) ReceiveWithTimeout(timeout time.Duration) (string, error) {
	if a.HasError {
		return "", errors.New("エージェントにエラーが発生しています")
	}

	data, err := a.receive(timeout)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(data)), nil
}

func (a Agent) Close() {
	a.Connection.Close()
	slog.Info("エージェントをクローズしました", "agent", a.String())
}

func (a Agent) String() string {
	return a.GameName
}

func (a Agent) MarshalJSON() ([]byte, error) {
	return json.Marshal(a.String())
}
