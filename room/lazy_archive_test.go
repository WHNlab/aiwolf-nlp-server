package room

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/oklog/ulid/v2"
)

func TestOwnerKnowledgeSurvivesReplayReload(t *testing.T) {
	for _, role := range []string{"SEER", "MEDIUM"} {
		t.Run(role, func(t *testing.T) {
			g, owner, _ := visibilityRoom(true)
			r := g.room
			r.Seats[0].Role = role
			r.Seats[1].GameName = "シオン"
			target := model.AgentView{Idx: 2, Role: model.R_WEREWOLF}
			if role == "SEER" {
				g.OnDivine("", 1, model.AgentView{Idx: 1}, target, model.GameState{})
			} else {
				g.OnExecute("", 1, &target, model.GameState{})
			}
			g.OnOwnerMessage("", 1, model.AgentView{Idx: 1}, "推理メモ")
			g.OnExecute("", 2, &model.AgentView{Idx: 1, Role: model.RoleFromString(role)}, model.GameState{})
			r.Status, r.finishedAt = StatusFinished, time.Now()
			before := r.PrivateView(owner)["knowledge"].(map[string]any)
			key := map[string]string{"SEER": "divine_results", "MEDIUM": "medium_results"}[role]
			if len(before[key].([]map[string]any)) != 1 {
				t.Fatalf("生存中の結果が1件ではありません: %v", before)
			}
			m := &Manager{archiveDir: t.TempDir()}
			if err := m.saveReplay(r); err != nil {
				t.Fatal(err)
			}
			r.manager = m
			r.mu.Lock()
			r.unloadEventsLocked()
			r.mu.Unlock()
			if len(r.Events) != 1 || !r.Events[0].Private {
				t.Fatal("保存後の私信が保持されませんでした")
			}
			for _, e := range r.Events[len(r.Events):cap(r.Events)] {
				if e != nil {
					t.Fatal("保存後に私信以外の参照が残っています")
				}
			}
			if after := r.PrivateView(owner)["knowledge"]; !reflect.DeepEqual(before, after) {
				t.Fatalf("対戦記録を再読込すると本人の知識が変わります: %v → %v", before, after)
			}
			if len(eventsOfType(g, owner, "owner_note")) != 1 || len(eventsOfType(g, nil, "owner_note")) != 0 {
				t.Fatal("対戦記録の読込で私信の閲覧範囲が変わりました")
			}
		})
	}
}

func TestUserRoomLimitBlocksOnlyTheSameHost(t *testing.T) {
	m, _ := newBatchRentalManager(t)
	host, _ := m.GetOrCreateSession("")
	rooms := make([]*Room, 0, maxActiveRoomsPerUser)
	for range maxActiveRoomsPerUser {
		r, err := m.CreateRoom(host, CreateParams{UserName: "主催者", AgentCount: 5, Mode: "spectate"})
		if err != nil {
			t.Fatal(err)
		}
		rooms = append(rooms, r)
	}
	if _, err := m.CreateRoom(host, CreateParams{UserName: "主催者", AgentCount: 5, Mode: "spectate"}); err != ErrTooManyUserRooms {
		t.Fatalf("利用者別の上限を超えて作成できました: %v", err)
	}
	other, _ := m.GetOrCreateSession("")
	if _, err := m.CreateRoom(other, CreateParams{UserName: "別人", AgentCount: 5, Mode: "spectate"}); err != nil {
		t.Fatalf("他人の作成まで拒否しました: %v", err)
	}
	if err := m.Close(rooms[0], host); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateRoom(host, CreateParams{UserName: "主催者", AgentCount: 5, Mode: "spectate"}); err != nil {
		t.Fatalf("閉室後に作成できません: %v", err)
	}
}

// 起動時にイベント本文を読まず、履歴の要求で読み込むことを確認する。
func TestInitArchiveKeepsEventsOnDisk(t *testing.T) {
	g, _, _ := visibilityRoom(true)
	g.OnTalk("g", 1, model.R_TALK, model.TalkView{Day: 1, Agent: model.AgentView{Idx: 1}, Text: "質問です"}, nil, model.GameState{})
	g.OnVote("g", 1, model.AgentView{Idx: 1}, model.AgentView{Idx: 2}, model.GameState{})
	g.room.day = 2 // 翌日に公開される投票を記録へ含める
	g.room.Status, g.room.finishedAt = StatusFinished, time.Now()

	dir := t.TempDir()
	saver := &Manager{archiveDir: dir}
	if err := saver.saveReplay(g.room); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIWOLF_REPLAY_DIR", dir)
	m := &Manager{rooms: map[string]*Room{}}
	if err := m.InitArchive(); err != nil {
		t.Fatal(err)
	}
	r := m.rooms[g.room.ID]
	if r == nil {
		t.Fatal("対戦記録が復元されませんでした")
	}
	if len(r.Events) != 0 || !r.eventsLazy {
		t.Fatal("起動時にイベント本文を読み込みました")
	}
	if r.seq != 2 {
		t.Fatalf("履歴の末尾が失われました: seq=%d", r.seq)
	}
	events, cursor := m.History(r, nil, 0)
	if len(events) != 2 || cursor != 2 || r.eventsLazy {
		t.Fatalf("閲覧時にイベントを読み込めませんでした: events=%d cursor=%d lazy=%v", len(events), cursor, r.eventsLazy)
	}
	if _, seq := m.History(r, nil, 0); seq != 2 {
		t.Fatal("2回目の閲覧で履歴が壊れました")
	}
}

// seq 未記録の旧フォーマットも末尾のseqから復元できることを確認する。
func TestInitArchiveReadsLegacyFileWithoutSeq(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AIWOLF_REPLAY_DIR", dir)
	id := ulid.Make().String()
	legacy := replayFile{
		Version: 1, ID: id, Name: "旧形式", AgentCnt: 5, Status: StatusFinished,
		FinishedAt: time.Now(), Seats: []replaySeat{},
		Events: []Event{{Seq: 1, Type: "day", Day: 1}, {Seq: 7, Type: "result", Day: 1}},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	m := &Manager{rooms: map[string]*Room{}}
	if err := m.InitArchive(); err != nil {
		t.Fatal(err)
	}
	r := m.rooms[id]
	if r == nil || r.seq != 7 || !r.eventsLazy {
		t.Fatalf("旧形式の記録を復元できませんでした: room=%v seq=%d", r != nil, r.seq)
	}
	events, _ := m.History(r, nil, 0)
	if len(events) != 2 {
		t.Fatalf("旧形式のイベントを読み込めませんでした: %d", len(events))
	}
}

// 読み込みはr.muで直列化されるため、並行の閲覧で壊れないことをrace検出器で確認する。
func TestLazyHistoryIsRaceFree(t *testing.T) {
	g, _, _ := visibilityRoom(false)
	g.OnTalk("g", 1, model.R_TALK, model.TalkView{Day: 1, Agent: model.AgentView{Idx: 1}, Text: "並行テスト"}, nil, model.GameState{})
	g.room.Status, g.room.finishedAt = StatusFinished, time.Now()
	dir := t.TempDir()
	saver := &Manager{archiveDir: dir}
	if err := saver.saveReplay(g.room); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIWOLF_REPLAY_DIR", dir)
	m := &Manager{rooms: map[string]*Room{}}
	if err := m.InitArchive(); err != nil {
		t.Fatal(err)
	}
	r := m.rooms[g.room.ID]
	var wg sync.WaitGroup
	wg.Add(8)
	for range 8 {
		go func() {
			defer wg.Done()
			if events, _ := m.History(r, nil, 0); len(events) != 1 {
				t.Error("履歴を読み込めませんでした")
			}
		}()
	}
	wg.Wait()
}

func TestUnavailableHistoryCanBeRetried(t *testing.T) {
	g, owner, _ := visibilityRoom(true)
	r := g.room
	g.OnTalk("", 1, model.R_TALK, model.TalkView{Agent: model.AgentView{Idx: 1}, Text: "発言"}, nil, model.GameState{})
	g.OnOwnerMessage("", 1, model.AgentView{Idx: 1}, "個別")
	r.Status, r.finishedAt = StatusFinished, time.Now()
	m := &Manager{archiveDir: t.TempDir()}
	r.manager = m
	if err := m.saveReplay(r); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.archiveDir, r.ID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r.unloadEventsLocked()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, broken := range []string{"", "{", `{"version":1,"id":"他室"}`} {
		if broken != "" {
			if err := os.WriteFile(path, []byte(broken), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if events, cursor, err := m.ReadHistory(r, owner, 1); err != ErrReplayUnavailable || events != nil || cursor != 1 || !r.eventsLazy {
			t.Fatalf("欠けた履歴を読み込み済みにしました: %d %d %v", len(events), cursor, err)
		}
		if err := m.saveReplay(r); err != ErrReplayUnavailable {
			t.Fatal("欠落状態の記録を書き戻しました")
		}
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	events, _, err := m.ReadHistory(r, owner, 0)
	if err != nil || len(events) != 2 || events[0].Text != "発言" || events[1].Text != "個別" {
		t.Fatalf("復旧失敗: %v %v", events, err)
	}
	events, _, err = m.ReadHistory(r, nil, 0)
	if err != nil || len(events) != 1 || events[0].Text != "発言" {
		t.Fatal("再読込後の公開範囲が変わりました")
	}
}
