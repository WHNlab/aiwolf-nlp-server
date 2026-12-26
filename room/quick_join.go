package room

import (
	"errors"
	"sort"
	"strings"
)

var ErrCreateRateLimited = errors.New("ルームの作成が多すぎます。しばらく待ってから作成してください")

func (m *Manager) DefaultAgentCount() int {
	if _, ok := m.base.Logic.Roles[5]; ok {
		return 5
	}
	smallest := 0
	for n := range m.base.Logic.Roles {
		if smallest == 0 || n < smallest {
			smallest = n
		}
	}
	return smallest
}

type QuickJoinParams struct {
	Name        string `json:"name"`
	AgentSource string `json:"agent_source"`
	AgentCount  int    `json:"agent_count"`
	RentalName  string `json:"rental_name"`
	RentalSkill string `json:"rental_skill"`
}

// 候補の選定から作成までを直列化し、同時参加による部屋の乱立を避ける。
func (m *Manager) QuickJoin(sess *Session, p QuickJoinParams, allowCreate func() bool) (*Room, string, error) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return nil, "", ErrNameRequired
	}
	if len([]rune(p.Name)) > maxUserNameLen {
		return nil, "", ErrNameTooLong
	}
	switch p.AgentSource {
	case "", "external":
	case "rental":
		if p.AgentCount != 0 && p.AgentCount != 5 || m.base.Game.Talk.Duration != nil || m.base.Game.Whisper.Duration != nil {
			return nil, "", ErrInvalidInput
		}
		p.AgentCount = 5
		if _, _, err := normalizeRentalProfile(p.RentalName, p.RentalSkill); err != nil {
			return nil, "", err
		}
	default:
		return nil, "", ErrInvalidInput
	}
	if _, ok := m.base.Logic.Roles[p.AgentCount]; p.AgentCount != 0 && !ok {
		return nil, "", ErrInvalidInput
	}

	m.quickMu.Lock()
	defer m.quickMu.Unlock()
	if m.isShuttingDown() {
		return nil, "", ErrShuttingDown
	}
	m.pruneExpired()
	type candidate struct {
		r    *Room
		open int
		mine bool
	}
	var candidates []candidate
	m.mu.Lock()
	for _, r := range m.rooms {
		if !r.Public || p.AgentCount != 0 && p.AgentCount != r.AgentCnt {
			continue
		}
		r.mu.Lock()
		if r.Status == StatusWaiting && m.clock().Before(r.deadlineLocked()) {
			_, open := r.occupancy()
			mine := r.seatByUser(sess.UserID) != nil
			if mine || open > 0 {
				candidates = append(candidates, candidate{r, open, mine})
			}
		}
		r.mu.Unlock()
	}
	m.mu.Unlock()
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.mine != b.mine {
			return a.mine
		}
		if a.open != b.open {
			return a.open < b.open
		}
		return a.r.createdAt.Before(b.r.createdAt)
	})
	for _, c := range candidates {
		if c.mine {
			return c.r, "already_joined", nil
		}
		_, err := m.Join(c.r, sess, p.Name, "participate", p.AgentSource, p.RentalName, p.RentalSkill)
		switch err {
		case nil:
			return c.r, "joined", nil
		case ErrRoomFull, ErrAlreadyStarted, ErrRoomExpired, ErrRentalReservationExpired:
			continue
		default:
			return nil, "", err
		}
	}
	if p.AgentCount == 0 {
		p.AgentCount = m.DefaultAgentCount()
	}
	params := CreateParams{
		RoomName: p.Name + "さんの公開ルーム", UserName: p.Name,
		AgentCount: p.AgentCount, Public: true, Mode: "participate",
		AgentSource: p.AgentSource, RentalName: p.RentalName, RentalSkill: p.RentalSkill,
	}
	r, err := m.createRoom(sess, params, allowCreate)
	if err != nil {
		return nil, "", err
	}
	return r, "created", nil
}
