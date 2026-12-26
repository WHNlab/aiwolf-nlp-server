package agentsession

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/gorilla/websocket"
)

var (
	ErrAuth     = errors.New("セッションが無効です")
	ErrCode     = errors.New("招待コードが無効または期限切れです")
	ErrConflict = errors.New("手番が終了したか、すでに異なる応答を送信しています")
	ErrInput    = errors.New("入力が不正です")
	ErrConnect  = errors.New("席に接続できません。招待を再発行してください")
)

const InviteTTL = 5 * time.Minute

type invitation struct {
	id, code   string
	room, seat string
	valid      func(resuming bool) bool
	rules      map[string]any
	expires    time.Time
	timer      *time.Timer
}

type Manager struct {
	mu              sync.Mutex
	ws              string
	invites, bySeat map[string]*invitation
	seats, sessions map[string]*SeatSession
	closed          bool
}

func New(ws string) *Manager {
	return &Manager{ws: ws, invites: make(map[string]*invitation), bySeat: make(map[string]*invitation), seats: make(map[string]*SeatSession), sessions: make(map[string]*SeatSession)}
}

// ブラウザの別タブでも失効を検知できるよう、引き換えには使えない識別子だけを返す。
func (m *Manager) Status(seat string) (inviteID string, connected bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.bySeat[seat]; i != nil && time.Now().Before(i.expires) {
		inviteID = i.id
	}
	s := m.seats[seat]
	return inviteID, s != nil && s.conn != nil
}

func (m *Manager) removeInviteLocked(i *invitation) {
	if i != nil && m.bySeat[i.seat] == i {
		i.timer.Stop()
		delete(m.invites, i.code)
		delete(m.bySeat, i.seat)
	}
}

type InviteResult struct {
	ID        string `json:"invite_id"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expires_in"`
}

func (m *Manager) Invite(room, seat, reuseID string, rules map[string]any, valid func(resuming bool) bool) (InviteResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || !valid(m.seats[seat] != nil) {
		return InviteResult{}, ErrCode
	}
	if prev := m.bySeat[seat]; prev != nil {
		// 再コピーだけでは、すでにAIへ渡したコードの有効期限を変えない。
		if left := time.Until(prev.expires); prev.id == reuseID && left > 0 {
			return InviteResult{prev.id, prev.code, int((left + time.Second - 1) / time.Second)}, nil
		}
		m.removeInviteLocked(prev)
	}
	for {
		raw := rand.Text()
		code := raw[:5] + "-" + raw[5:10]
		if m.invites[code] != nil {
			continue
		}
		i := &invitation{id: rand.Text(), code: code, room: room, seat: seat, valid: valid, rules: rules, expires: time.Now().Add(InviteTTL)}
		m.invites[code], m.bySeat[seat] = i, i
		i.timer = time.AfterFunc(InviteTTL, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.removeInviteLocked(i)
		})
		return InviteResult{i.id, i.code, int(InviteTTL.Seconds())}, nil
	}
}

type JoinInput struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func (m *Manager) Join(ctx context.Context, in JoinInput) (map[string]any, error) {
	name, err := model.NormalizeBotName(in.Name)
	if err != nil {
		return nil, err
	}
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	m.mu.Lock()
	i := m.invites[code]
	m.removeInviteLocked(i)
	if m.closed || i == nil || !time.Now().Before(i.expires) || !i.valid(m.seats[i.seat] != nil) {
		m.mu.Unlock()
		return nil, ErrCode
	}
	s := m.seats[i.seat]
	if s == nil {
		// 接続待ちで他席を止めないよう、席だけを先に確保する。
		s = &SeatSession{changed: make(chan struct{}), done: make(map[string]Action), history: make(map[int]map[string]any), name: name}
		m.seats[i.seat] = s
		m.mu.Unlock()
		u := m.ws + "?" + url.Values{"room_id": {i.room}, "seat_token": {i.seat}}.Encode()
		dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
		conn, resp, err := dialer.DialContext(ctx, u, nil)
		if resp != nil {
			resp.Body.Close()
		}
		m.mu.Lock()
		if err != nil || m.closed || !i.valid(true) {
			if conn != nil {
				conn.Close()
			}
			delete(m.seats, i.seat)
			m.mu.Unlock()
			return nil, ErrConnect
		}
		s.conn = conn
		go m.read(i.seat, s)
	} else if s.conn == nil {
		m.mu.Unlock()
		return nil, ErrConnect
	}
	defer m.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil, ErrConnect
	}
	delete(m.sessions, s.token)
	s.token = rand.Text()
	s.viewerURL, _ = i.rules["viewer_url"].(string)
	m.sessions[s.token] = s
	s.signal()
	out := s.snapshot(0, true)
	out["rules"] = i.rules
	out["session"] = s.token
	return out, nil
}

func (m *Manager) read(seat string, s *SeatSession) {
	defer s.conn.Close()
	for {
		var p packet
		if s.conn.ReadJSON(&p) != nil || !s.receive(p) {
			break
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(m.seats, seat)
	s.ended = true
	s.pending = nil
	s.signal()
	token := s.token
	// 最後のポーリングでFINISHを回収できるよう短時間だけ残す。
	if s.finished {
		time.AfterFunc(5*time.Minute, func() { m.mu.Lock(); defer m.mu.Unlock(); delete(m.sessions, token) })
	} else {
		delete(m.sessions, token)
		s.token = ""
	}
}

func (m *Manager) lookup(token string) *SeatSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[token]
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, i := range m.invites {
		m.removeInviteLocked(i)
	}
	clear(m.sessions)
	for _, s := range m.seats {
		if s.conn != nil {
			s.conn.Close()
		}
	}
}
