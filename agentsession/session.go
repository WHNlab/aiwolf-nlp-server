package agentsession

import (
	"context"
	"crypto/rand"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/gorilla/websocket"
)

type packet struct {
	Seq      int            `json:"seq"`
	Day      int            `json:"day"`
	Profile  any            `json:"profile,omitempty"`
	Request  string         `json:"request"`
	Info     map[string]any `json:"info,omitempty"`
	Setting  map[string]any `json:"setting,omitempty"`
	Talks    []any          `json:"talk_history,omitempty"`
	Whispers []any          `json:"whisper_history,omitempty"`
	Talk     map[string]any `json:"new_talk,omitempty"`
	Whisper  map[string]any `json:"new_whisper,omitempty"`
	Owner    any            `json:"owner_messages,omitempty"`
}

type Action struct {
	ID         string `json:"request_id"`
	Text       string `json:"text,omitempty"`
	Target     string `json:"target,omitempty"`
	Note       string `json:"note,omitempty"`
	Expression string `json:"expression,omitempty"`
}

type request struct {
	id, kind string
	deadline time.Time
	targets  []string
	free     bool
}

type SeatSession struct {
	mu              sync.Mutex
	conn            *websocket.Conn
	name, token     string
	viewerURL       string
	changed         chan struct{}
	ended, finished bool
	info, setting   map[string]any
	history         map[int]map[string]any
	events          []packet
	cursor          int
	pending, sent   *request
	done            map[string]Action
}

func (s *SeatSession) signal() { close(s.changed); s.changed = make(chan struct{}) }

func field(m map[string]any, key string) map[string]any { v, _ := m[key].(map[string]any); return v }
func number(m map[string]any, key string) int           { v, _ := m[key].(float64); return int(v) }

func (s *SeatSession) canSpeak() bool {
	for _, key := range []string{"remain_count", "remain_length"} {
		if n, ok := s.info[key].(float64); ok && n <= 0 {
			return false
		}
	}
	return true
}

func (s *SeatSession) targets(kind string) []string {
	var out []string
	for name, status := range field(s.info, "status_map") {
		if status != "ALIVE" {
			continue
		}
		if name == s.info["agent"] && !(kind == "VOTE" && field(s.setting, "vote")["allow_self_vote"] == true) {
			continue
		}
		if kind == "ATTACK" && field(s.info, "role_map")[name] == "WEREWOLF" {
			continue
		}
		out = append(out, name)
	}
	slices.Sort(out)
	if kind == "ATTACK" && field(s.setting, "attack_vote")["allow_no_target"] == true {
		out = append(out, "None")
	}
	return out
}

func (s *SeatSession) receive(p packet) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.signal()
	if p.Request == "NAME" {
		s.pending, s.sent = nil, nil
		s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		return s.conn.WriteMessage(websocket.TextMessage, []byte(s.name)) == nil
	}
	if p.Setting != nil {
		s.setting = p.Setting
	}
	if p.Info != nil {
		p.Owner = p.Info["owner_messages"]
		delete(p.Info, "owner_messages")
		s.info = p.Info
		day := number(s.info, "day") - 1
		results := map[string]any{}
		for _, key := range []string{"divine_result", "medium_result", "vote_list", "attack_vote_list", "executed_agent", "attacked_agent"} {
			if v, ok := s.info[key]; ok {
				results[key] = v
			}
		}
		if len(results) > 0 {
			s.history[day] = results
		}
	}
	// 各通知に状態全体を繰り返さず、初回にしか届かないプロフィールを残す。
	s.cursor++
	p.Seq = s.cursor
	p.Day = number(s.info, "day")
	p.Profile = p.Info["profile"]
	p.Info = nil
	p.Setting = nil
	if len(s.events) == 512 {
		s.events = slices.Delete(s.events, 0, 1)
	}
	s.events = append(s.events, p)
	if strings.HasSuffix(p.Request, "_BROADCAST") {
		// 自分の発言が反映された残量を確認してから、同じフェーズの次の手番を渡す。
		if r := s.sent; r != nil && p.Request == r.kind+"_BROADCAST" {
			msg := p.Talk
			if r.kind == "WHISPER" {
				msg = p.Whisper
			}
			if msg["agent"] != nil && msg["agent"] == s.info["agent"] {
				s.sent = nil
				if s.canSpeak() {
					r.id = rand.Text()
					s.pending = r
				}
			}
		}
		return true
	}
	s.pending, s.sent = nil, nil
	if p.Request == "FINISH" {
		s.finished = true
		return false
	}
	kind := strings.TrimSuffix(p.Request, "_PHASE_START")
	r := &request{id: rand.Text(), kind: kind, free: kind != p.Request}
	timeout := number(field(s.setting, "timeout"), "action")
	switch kind {
	case "TALK", "WHISPER":
		if r.free {
			if !s.canSpeak() {
				return true
			}
			timeout = number(field(s.setting, strings.ToLower(kind)), "duration")
		}
	case "VOTE", "DIVINE", "GUARD", "ATTACK":
		r.targets = s.targets(kind)
	default:
		return true
	}
	r.deadline = time.Now().Add(time.Duration(timeout) * time.Millisecond)
	s.pending = r
	return true
}

// 受信済みパケットは変更せず、更新されるコンテナだけを複製してロック外でJSON化する。
func (s *SeatSession) snapshot(after int, state bool) map[string]any {
	out := map[string]any{"cursor": s.cursor, "info": s.info, "setting": s.setting, "finished": s.finished, "pending": nil}
	if s.viewerURL != "" {
		out["viewer_url"] = s.viewerURL
	}
	start := s.cursor - len(s.events)
	if state {
		out["history"] = maps.Clone(s.history)
		after = 0
	}
	out["history_gap"] = after < start
	out["events"] = slices.Clone(s.events[max(after-start, 0):])
	if len(s.events) == 0 {
		out["events"] = []packet{}
	}
	if r := s.pending; r != nil && time.Now().Before(r.deadline) {
		out["pending"] = map[string]any{"request_id": r.id, "action": r.kind, "deadline": r.deadline, "remaining_ms": max(0, time.Until(r.deadline).Milliseconds()), "targets": r.targets}
	}
	return out
}

func (m *Manager) Wait(ctx context.Context, token string, after, wait int) (map[string]any, error) {
	if after < 0 || wait < 0 || wait > 45 {
		return nil, ErrInput
	}
	return m.view(ctx, token, after, wait, false)
}

func (m *Manager) State(ctx context.Context, token string) (map[string]any, error) {
	return m.view(ctx, token, 0, 0, true)
}

func (m *Manager) view(ctx context.Context, token string, after, wait int, state bool) (map[string]any, error) {
	s := m.lookup(token)
	if s == nil {
		return nil, ErrAuth
	}
	timer := time.NewTimer(time.Duration(wait) * time.Second)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.token != token {
			s.mu.Unlock()
			return nil, ErrAuth
		}
		if after > s.cursor {
			s.mu.Unlock()
			return nil, ErrInput
		}
		if wait == 0 || after < s.cursor || s.finished || (s.pending != nil && time.Now().Before(s.pending.deadline)) {
			out := s.snapshot(after, state)
			s.mu.Unlock()
			return out, nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			wait = 0
		}
	}
}

func (m *Manager) Act(token string, a Action) (map[string]any, error) {
	s := m.lookup(token)
	if s == nil {
		return nil, ErrAuth
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != token {
		return nil, ErrAuth
	}
	ok := map[string]any{"accepted": true, "request_id": a.ID}
	if prev, exists := s.done[a.ID]; exists {
		if prev == a {
			return ok, nil
		}
		return nil, ErrConflict
	}
	r := s.pending
	if r == nil || r.id != a.ID || !time.Now().Before(r.deadline) {
		return nil, ErrConflict
	}
	if utf8.RuneCountInString(a.Note) > 1000 || a.Expression != "" && (r.kind != "TALK" || !model.ValidExpression(a.Expression)) {
		return nil, ErrInput
	}
	value := a.Target
	if r.kind == "TALK" || r.kind == "WHISPER" {
		if strings.TrimSpace(a.Text) == "" || a.Target != "" || utf8.RuneCountInString(a.Text) > 4000 {
			return nil, ErrInput
		}
		value = a.Text
	} else if a.Text != "" || !slices.Contains(r.targets, a.Target) {
		return nil, ErrInput
	}
	s.pending = nil
	s.conn.SetWriteDeadline(r.deadline)
	if err := s.conn.WriteJSON(map[string]string{"response": value, "note": a.Note, "expression": a.Expression}); err != nil {
		s.conn.Close()
		return nil, ErrConnect
	}
	s.done[a.ID] = a
	if r.free && strings.TrimSpace(value) != "Over" {
		s.sent = r
	}
	s.signal()
	return ok, nil
}
