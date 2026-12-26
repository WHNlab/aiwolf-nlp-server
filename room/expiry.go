package room

import (
	"log/slog"
	"sort"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

const (
	rentalWaitingTTL      = 10 * time.Minute // レンタルAIは全体の枠が少ないため短くする
	waitingRoomTTL        = time.Hour
	closedRoomRetention   = 5 * time.Minute
	sessionIdleTTL        = 24 * time.Hour
	defaultSweepInterval  = 30 * time.Second
	maxActiveRooms        = 100
	maxActiveRoomsPerUser = 5
	maxSessions           = 10000
	maxSubscribersPerRoom = 100

	adviceWindow     = time.Minute
	maxAdvicePerWin  = 5
	maxAdvicePerGame = 50
)

func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// startSweeper はリクエストが来なくても期限切れを解放する定期処理を一度だけ起動する。
func (m *Manager) startSweeper() {
	m.sweepOnce.Do(func() {
		interval := m.sweepInterval
		if interval <= 0 {
			interval = defaultSweepInterval
		}
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-m.stopSweep:
					return
				case <-ticker.C:
					m.pruneExpired()
					m.pruneSessions()
				}
			}
		}()
	})
}

// reserveRentalLocked は r.mu 保持中に呼ぶ。
func (m *Manager) reserveRentalLocked(r *Room) {
	if r.rentalDeadline.IsZero() {
		r.rentalDeadline = m.clock().Add(rentalWaitingTTL)
	}
}

// deadlineLocked は待機ルームを閉じる時刻を返す。r.mu 保持中に呼ぶ。
func (r *Room) deadlineLocked() time.Time {
	deadline := r.createdAt.Add(waitingRoomTTL)
	if r.rentalDeadline.IsZero() || !r.rentalDeadline.Before(deadline) {
		return deadline
	}
	for _, s := range r.Seats {
		if s.Source == "rental" {
			return r.rentalDeadline
		}
	}
	return deadline
}

// expireLocked は期限切れの待機ルームを閉じ、閉じた場合にtrueを返す。r.mu 保持中に呼ぶ。
func (m *Manager) expireLocked(r *Room) bool {
	if r.Status != StatusWaiting || m.clock().Before(r.deadlineLocked()) {
		return false
	}
	slog.Info("開始期限が切れた待機ルームを閉じます", "room", r.ID)
	m.closeRoomLocked(r, ErrRoomExpired.Error())
	return true
}

// closeRoomLocked は待機ルームを閉じて席の資源を解放する。r.mu 保持中に呼ぶ。
func (m *Manager) closeRoomLocked(r *Room, reason string) {
	r.Status = StatusClosed
	r.AbortMsg = reason
	r.closedAt = m.clock()
	for _, seat := range r.Seats {
		if seat.Source == "rental" {
			if d := m.rentalDriver(); d != nil {
				d.Detach(seat)
			}
			seat.RentalState = "failed"
		}
		seat.Connected = false
	}
	m.releaseSeatsLocked(r)
	m.broadcastLocked(r)
	m.closeSubscribersLocked(r)
}

// releaseGameLocked は終了した試合のゲームと接続を手放す。記録は30日残るため。r.mu 保持中に呼ぶ。
func (m *Manager) releaseGameLocked(r *Room) {
	r.game = nil
	for _, seat := range r.Seats {
		if seat.Substitute == "rental" {
			m.rentalDriver().Detach(seat)
		}
		seat.responder = nil
	}
	if driver, ok := m.rentalDriver().(substituteDriver); ok {
		driver.EndMatch(r.ID)
	}
	m.releaseSeatsLocked(r)
}

// releaseSeatsLocked は招待トークンと接続を破棄する。r.mu 保持中に呼ぶ。
func (m *Manager) releaseSeatsLocked(r *Room) {
	for _, seat := range r.Seats {
		// 本人の写真は対戦中だけ公開し、永続化したリプレイにも含めない。
		seat.photo, seat.photoID = nil, ""
		if old, ok := m.seatConns.LoadAndDelete(seat); ok {
			old.(*model.Connection).Conn.Close()
		}
		if seat.Token != "" {
			m.seatTokens.Delete(seat.Token)
		}
	}
}

// activeRoomsLocked は m.mu 保持中に呼ぶ。
func (m *Manager) activeRoomsLocked() int {
	n := 0
	for _, r := range m.rooms {
		r.mu.Lock()
		if r.Status == StatusWaiting || r.Status == StatusStarting || r.Status == StatusRunning {
			n++
		}
		r.mu.Unlock()
	}
	return n
}

// userActiveRoomsLocked は利用者が主催する待機中・進行中のルーム数を返す。m.mu 保持中に呼ぶ。
func (m *Manager) userActiveRoomsLocked(userID string) int {
	n := 0
	for _, r := range m.rooms {
		r.mu.Lock()
		if r.HostID == userID && (r.Status == StatusWaiting || r.Status == StatusStarting || r.Status == StatusRunning) {
			n++
		}
		r.mu.Unlock()
	}
	return n
}

// memberIDsLocked は m.mu 保持中に呼ぶ。
func (m *Manager) memberIDsLocked() map[string]bool {
	members := map[string]bool{}
	for _, r := range m.rooms {
		r.mu.Lock()
		for id := range r.Members {
			members[id] = true
		}
		r.mu.Unlock()
	}
	return members
}

// pruneSessions はどの部屋にも属さず使われていないセッションを破棄する。
func (m *Manager) pruneSessions() {
	m.mu.Lock()
	defer m.mu.Unlock()
	members := m.memberIDsLocked()
	now := m.clock()
	for token, s := range m.sessions {
		if !members[s.UserID] && now.Sub(s.lastSeen) >= sessionIdleTTL {
			delete(m.sessions, token)
		}
	}
}

// evictSessionLocked はCookieなしの大量アクセスで増え続けないよう、部屋に属さない古いものから1割を破棄する。m.mu 保持中に呼ぶ。
func (m *Manager) evictSessionLocked() {
	members := m.memberIDsLocked()
	idle := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if !members[s.UserID] {
			idle = append(idle, s)
		}
	}
	sort.Slice(idle, func(i, j int) bool { return idle[i].lastSeen.Before(idle[j].lastSeen) })
	for _, s := range idle[:min(len(idle), maxSessions/10)] {
		delete(m.sessions, s.Token)
	}
}

// countAdviceLocked は助言の頻度と件数を制限する。r.mu 保持中に呼ぶ。
func (m *Manager) countAdviceLocked(seat *Seat) error {
	if seat.adviceCount >= maxAdvicePerGame {
		return ErrAdviceLimit
	}
	now := m.clock()
	recent := seat.adviceTimes[:0]
	for _, t := range seat.adviceTimes {
		if now.Sub(t) < adviceWindow {
			recent = append(recent, t)
		}
	}
	seat.adviceTimes = recent
	if len(recent) >= maxAdvicePerWin {
		return ErrAdviceRateLimited
	}
	seat.adviceTimes = append(recent, now)
	seat.adviceCount++
	return nil
}
