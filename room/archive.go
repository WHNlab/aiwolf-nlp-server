package room

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/oklog/ulid/v2"
)

const replayRetention = 30 * 24 * time.Hour

type replaySeat struct {
	ID         string `json:"id"`
	UserName   string `json:"user_name"`
	Team       string `json:"team"`
	GameName   string `json:"game_name"`
	AgentIdx   int    `json:"agent_idx"`
	Alive      bool   `json:"alive"`
	Role       string `json:"role"`
	Connected  bool   `json:"connected"`
	Expression string `json:"expression,omitempty"`
	Substitute string `json:"substitute,omitempty"`
}

// replayFile にCookie・接続トークン・個別相談を含めない。
type replayFile struct {
	Version    int            `json:"version"`
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Public     bool           `json:"public"`
	Mode       string         `json:"mode,omitempty"`
	AgentCnt   int            `json:"agent_count"`
	Status     Status         `json:"status"`
	WinSide    string         `json:"win_side"`
	AbortMsg   string         `json:"abort_message"`
	Day        int            `json:"day"`
	CreatedAt  time.Time      `json:"created_at"`
	FinishedAt time.Time      `json:"finished_at"`
	Roles      map[string]int `json:"roles"`
	Seats      []replaySeat   `json:"seats"`
	// seq は一覧用に履歴の末尾を覚える。イベントは閲覧時に読み直すため起動時は使わない。
	Seq    int     `json:"seq,omitempty"`
	Events []Event `json:"events"`
}

// replaySummary は起動時にイベント本文をメモリに展開しないための概要部。
// replayFile と同じキーから読み、events だけを捨てる。
type replaySummary struct {
	Version    int            `json:"version"`
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Public     bool           `json:"public"`
	Mode       string         `json:"mode,omitempty"`
	AgentCnt   int            `json:"agent_count"`
	Status     Status         `json:"status"`
	WinSide    string         `json:"win_side"`
	AbortMsg   string         `json:"abort_message"`
	Day        int            `json:"day"`
	CreatedAt  time.Time      `json:"created_at"`
	FinishedAt time.Time      `json:"finished_at"`
	Roles      map[string]int `json:"roles"`
	Seats      []replaySeat   `json:"seats"`
	Seq        int            `json:"seq"`
}

// InitArchive は既存の対戦記録を読み込み、保存先の問題を起動時に検出する。
func (m *Manager) InitArchive() error {
	dir := os.Getenv("AIWOLF_REPLAY_DIR")
	if dir == "" {
		dir = filepath.Join("data", "room-replays")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("対戦記録の保存先を作成できません: %w", err)
	}
	probe, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("対戦記録の保存先に書き込めません: %w", err)
	}
	probe.Close()
	os.Remove(probe.Name())
	m.archiveDir = dir
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("対戦記録を読み込めません: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		id := entry.Name()[:len(entry.Name())-len(".json")]
		if _, err := ulid.ParseStrict(id); err != nil {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			slog.Warn("対戦記録を読み込めませんでした", "path", path, "error", err)
			continue
		}
		var saved replaySummary
		if err := json.Unmarshal(data, &saved); err != nil || saved.Version != 1 || saved.ID != id ||
			(saved.Status != StatusFinished && saved.Status != StatusAborted) || saved.FinishedAt.IsZero() {
			slog.Warn("不正な対戦記録を読み飛ばしました", "path", path)
			continue
		}
		if time.Since(saved.FinishedAt) >= replayRetention {
			if err := os.Remove(path); err != nil {
				slog.Warn("期限切れの対戦記録を削除できませんでした", "path", path, "error", err)
			}
			continue
		}
		r := &Room{
			ID: saved.ID, Name: saved.Name, Public: saved.Public, AgentCnt: saved.AgentCnt,
			Status: saved.Status, WinSide: saved.WinSide, AbortMsg: saved.AbortMsg,
			day: saved.Day, createdAt: saved.CreatedAt, finishedAt: saved.FinishedAt,
			archived: true, archivedMode: saved.Mode, archivedRoles: saved.Roles, Members: map[string]*Member{},
			Events: []*Event{}, subs: map[int]*subscriber{},
			phase: model.PublicPhaseFinished,
			seq:   saved.Seq, eventsLazy: true, manager: m,
		}
		for _, seat := range saved.Seats {
			r.Seats = append(r.Seats, &Seat{ID: seat.ID, UserName: seat.UserName, Team: seat.Team,
				GameName: seat.GameName, AgentIdx: seat.AgentIdx, Alive: seat.Alive,
				Role: seat.Role, Connected: seat.Connected, Expression: seat.Expression, Substitute: seat.Substitute})
		}
		if r.seq == 0 {
			// seq 未記録の旧ファイルだけ、末尾のseqを取るため一度展開する。
			var legacy replayFile
			if err := json.Unmarshal(data, &legacy); err == nil {
				for i := range legacy.Events {
					if legacy.Events[i].Seq > r.seq {
						r.seq = legacy.Events[i].Seq
					}
				}
			}
		}
		m.rooms[r.ID] = r
	}
	return nil
}

// ディスクに保存しない私信を残しつつ、スライス末尾の公開イベントへの参照も解放する。
func (r *Room) unloadEventsLocked() {
	r.Events = slices.DeleteFunc(r.Events, func(e *Event) bool { return r.canSee(e, nil) })
	r.eventsLazy = true
}

// ensureEventsLocked はアーカイブ済みルームのイベントを閲覧時にだけ読み込む。r.mu 保持中に呼ぶ。
// 復旧後に読み直せるよう、全履歴を組み立てるまで未読のままにする。
func (r *Room) ensureEventsLocked() error {
	if !r.eventsLazy {
		return nil
	}
	if r.manager == nil || r.manager.archiveDir == "" {
		return ErrReplayUnavailable
	}
	path := filepath.Join(r.manager.archiveDir, r.ID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		slog.Warn("対戦記録のイベントを読み込めませんでした", "room", r.ID, "error", err)
		return ErrReplayUnavailable
	}
	var saved replayFile
	if err := json.Unmarshal(data, &saved); err != nil || saved.ID != r.ID || saved.Version != 1 {
		slog.Warn("対戦記録のイベント形式が不正です", "room", r.ID, "error", err)
		return ErrReplayUnavailable
	}
	// OnlyIdxは公開ファイルに残らない。終了時も本人が生前に知った判定だけを復元する。
	for i := range saved.Events {
		e := &saved.Events[i]
		r.seq = max(r.seq, e.Seq)
		switch e.Type {
		case "divine_result":
			if e.FromIdx != nil {
				e.OnlyIdx = []int{*e.FromIdx}
			}
		case "medium_result":
			e.OnlyIdx = r.idxOfRole("MEDIUM")
		}
	}
	// 記録へ保存されない限定公開・個別イベントはメモリに残っているため、seq順に併合する。
	merged := make([]*Event, 0, len(saved.Events)+len(r.Events))
	i, j := 0, 0
	for i < len(saved.Events) && j < len(r.Events) {
		if saved.Events[i].Seq <= r.Events[j].Seq {
			merged = append(merged, &saved.Events[i])
			i++
		} else {
			merged = append(merged, r.Events[j])
			j++
		}
	}
	for ; i < len(saved.Events); i++ {
		merged = append(merged, &saved.Events[i])
	}
	for ; j < len(r.Events); j++ {
		merged = append(merged, r.Events[j])
	}
	r.Events = merged
	r.eventsLazy = false
	return nil
}

func (m *Manager) saveReplay(r *Room) error {
	if m.archiveDir == "" {
		return fmt.Errorf("対戦記録の保存先が初期化されていません")
	}
	r.mu.Lock()
	if err := r.ensureEventsLocked(); err != nil {
		r.mu.Unlock()
		return err
	}
	saved := replayFile{
		Version: 1, Mode: r.modeName(), ID: r.ID, Name: r.Name, Public: r.Public,
		AgentCnt: r.AgentCnt, Status: r.Status, WinSide: r.WinSide, AbortMsg: r.AbortMsg,
		Day: r.day, CreatedAt: r.createdAt, FinishedAt: r.finishedAt,
		Roles: r.roleMap(), Seats: make([]replaySeat, 0, len(r.Seats)),
		Seq: r.seq, Events: make([]Event, 0, len(r.Events)),
	}
	for _, s := range r.Seats {
		saved.Seats = append(saved.Seats, replaySeat{ID: s.ID, UserName: s.UserName,
			Team: s.Team, GameName: s.GameName, AgentIdx: s.AgentIdx,
			Alive: s.Alive, Role: s.Role, Connected: s.Connected, Expression: s.Expression, Substitute: s.Substitute})
	}
	for _, e := range r.Events {
		if r.canSee(e, nil) {
			saved.Events = append(saved.Events, *e)
		}
	}
	r.mu.Unlock()
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(m.archiveDir, ".replay-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(m.archiveDir, saved.ID+".json"))
}

// 閉室直後は、閲覧者が終了理由を取得する時間を残す。
func (r *Room) expiredLocked(now time.Time) (old, closed bool) {
	return !r.finishedAt.IsZero() && now.Sub(r.finishedAt) >= replayRetention,
		r.Status == StatusClosed && now.Sub(r.closedAt) >= closedRoomRetention
}

func (m *Manager) pruneExpired() {
	m.mu.Lock()
	var expired []string
	now := m.clock()
	for id, r := range m.rooms {
		r.mu.Lock()
		m.expireLocked(r)
		old, closed := r.expiredLocked(now)
		r.mu.Unlock()
		if old || closed {
			delete(m.rooms, id)
		}
		if old {
			expired = append(expired, id)
		}
	}
	m.mu.Unlock()
	for _, id := range expired {
		if m.archiveDir != "" {
			if err := os.Remove(filepath.Join(m.archiveDir, id+".json")); err != nil && !os.IsNotExist(err) {
				slog.Warn("期限切れの対戦記録を削除できませんでした", "room", id, "error", err)
			}
		}
	}
}
