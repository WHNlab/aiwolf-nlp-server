package rental

import (
	"encoding/json"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
)

// 対戦開始後は別の接続で席を取り直せない。通常のレンタルと同じ枠を予約し、応答だけを返す。
func (m *Manager) AcquireSubstitute(r *room.Room, seat *room.Seat) func([]byte) string {
	if ok, _ := m.Available(); !ok || m.providerError() != nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(m.workers) >= maxWorkers || m.workers[seat] != nil {
		return nil
	}
	w := newWorker(m, r, seat, seat.GameName, "", "", nil)
	m.workers[seat] = w
	return func(data []byte) string {
		var packet packetIn
		if json.Unmarshal(data, &packet) != nil || packet.Info == nil || packet.Setting == nil || !actionRequests[packet.Request] || w.ctx.Err() != nil {
			return ""
		}
		// 代打には当日分を毎回まとめて渡す。直前までの会話を二重に追加しない。
		w.mu.Lock()
		w.talks, w.whispers = nil, nil
		w.mu.Unlock()
		w.observe(&packet)
		d := w.decide(packet.Request)
		d.Note = ""
		return d.encode()
	}
}

// 代打はFINISHを受信しないため、対戦終了時にルームから予算の集計を閉じる。
func (m *Manager) EndMatch(roomID string) {
	m.budget.EndMatch(roomID)
}
