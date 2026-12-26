package room

import (
	"log/slog"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// ライブの試合の確定時に一度だけ集計する。リプレイ読込・観戦・追加のレンタル席は対象外。
func (m *Manager) recordResultsLocked(r *Room, winner model.Team) {
	if m.Players == nil || winner == model.T_NONE {
		return
	}
	for _, seat := range r.Seats {
		team := model.RoleFromString(seat.Role).Team
		if !seat.player.Valid() || seat.UserID == "" || team == model.T_NONE {
			continue
		}
		if err := m.Players.Record(seat.player, team == winner, seat.Substitute != ""); err != nil {
			seat.statsFailed = true
			slog.Error("戦績を保存できませんでした", "room", r.ID, "seat", seat.ID, "error", err)
		}
	}
}

// 別の戦績へ切り替えても、進行中の席や部屋主の操作権を失わないようにする。
func (m *Manager) HasActiveSeatOrHost(sess *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rooms {
		r.mu.Lock()
		active := (r.Status == StatusWaiting || r.Status == StatusStarting || r.Status == StatusRunning) && (r.HostID == sess.UserID || r.seatByUser(sess.UserID) != nil)
		r.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

// 復旧コードを消費した直後に同じファイルを読み直すと、一時障害で新しいコードを渡せなくなる。
func (m *Manager) RestorePlayer(code string) (*Session, string, error) {
	token, replacement, err := m.Players.Restore(code)
	if err != nil {
		return nil, "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.newSessionLocked(token), replacement, nil
}
