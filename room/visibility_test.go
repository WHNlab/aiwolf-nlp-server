package room

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/oklog/ulid/v2"
)

// 5人村相当。席1は生存する村人、席2は死亡した所有者（神視点）。
func visibilityRoom(voteVisibility bool) (*gameRecorder, *Session, *Session) {
	r := &Room{
		ID: ulid.Make().String(), AgentCnt: 2, Status: StatusRunning, day: 1,
		Members: map[string]*Member{}, subs: map[int]*subscriber{},
		Seats: []*Seat{
			{ID: "s1", UserID: "alive", AgentIdx: 1, Alive: true, Role: "VILLAGER"},
			{ID: "s2", UserID: "dead", AgentIdx: 2, Alive: false, god: true, Role: "VILLAGER"},
		},
	}
	r.Config.Game.VoteVisibility = voteVisibility
	return &gameRecorder{manager: &Manager{}, room: r}, &Session{UserID: "alive"}, &Session{UserID: "dead"}
}

func eventsOfType(g *gameRecorder, sess *Session, kind string) []*Event {
	all, _ := g.manager.History(g.room, sess, 0)
	out := []*Event{}
	for _, e := range all {
		if e.Type == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestFreeformTalkIsRecordedOnce(t *testing.T) {
	g, alive, _ := visibilityRoom(false)
	agent := model.AgentView{Idx: 1}
	talk := model.TalkView{Day: 1, Agent: agent, Text: "こんにちは"}
	// logic がグループチャット方式で行う通知順を再現する。
	g.OnTalk("g", 1, model.R_TALK, talk, nil, model.GameState{})
	g.OnFreeformTalk("g", agent, model.R_TALK, talk)
	if got := len(eventsOfType(g, alive, "talk")); got != 1 {
		t.Fatalf("talk events = %d", got)
	}
}

func TestHiddenVotesStayHiddenUntilEnd(t *testing.T) {
	g, alive, dead := visibilityRoom(false)
	ch := make(chan json.RawMessage, 8)
	g.room.subs[1] = &subscriber{ch: ch, session: alive}
	g.room.subs[2] = &subscriber{ch: ch, session: dead}
	g.OnVote("g", 1, model.AgentView{Idx: 1}, model.AgentView{Idx: 2}, model.GameState{})
	g.room.day = 2
	for name, sess := range map[string]*Session{"生存者": alive, "死亡者": dead, "観戦者": nil} {
		if len(eventsOfType(g, sess, "vote")) != 0 {
			t.Errorf("%sに非公開の投票が見えます", name)
		}
	}
	if len(ch) != 0 {
		t.Error("非公開の投票がSSEで配信されました")
	}
	for _, status := range []Status{StatusFinished, StatusAborted} {
		g.room.Status = status
		if len(eventsOfType(g, nil, "vote")) != 1 {
			t.Errorf("%s後に投票が公開されません", status)
		}
	}
}

func TestPublicVotesKeepNextDayReveal(t *testing.T) {
	g, alive, dead := visibilityRoom(true)
	g.OnVote("g", 1, model.AgentView{Idx: 1}, model.AgentView{Idx: 2}, model.GameState{})
	if len(eventsOfType(g, alive, "vote")) != 0 || len(eventsOfType(g, nil, "vote")) != 0 || len(eventsOfType(g, dead, "vote")) != 1 {
		t.Fatal("当日は神視点だけに見える必要があります")
	}
	g.room.day = 2
	if len(eventsOfType(g, alive, "vote")) != 1 || len(eventsOfType(g, nil, "vote")) != 1 {
		t.Fatal("翌日に公開されません")
	}
}

func TestGuardedAttackLooksLikeNoAttack(t *testing.T) {
	g, alive, dead := visibilityRoom(false)
	ch := make(chan json.RawMessage, 8)
	g.room.subs[1] = &subscriber{ch: ch}
	g.OnAttack("g", 1, nil, false, model.GameState{})
	g.OnAttack("g", 1, &model.AgentView{Idx: 1}, true, model.GameState{})
	for name, sess := range map[string]*Session{"生存者": alive, "観戦者": nil} {
		got := eventsOfType(g, sess, "attack")
		if len(got) != 2 {
			t.Fatalf("%s: attack events = %d", name, len(got))
		}
		plain, masked := *got[0], *got[1]
		if masked.Seq != plain.Seq+1 {
			t.Errorf("%s: seq に欠番があります", name)
		}
		masked.Seq, masked.CreatedAt = plain.Seq, plain.CreatedAt
		a, _ := json.Marshal(plain)
		b, _ := json.Marshal(masked)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: 護衛成功を区別できます %s / %s", name, a, b)
		}
	}
	<-ch
	var pushed struct{ Event Event }
	if err := json.Unmarshal(<-ch, &pushed); err != nil || pushed.Event.ToIdx != nil || *pushed.Event.Guarded {
		t.Errorf("SSEから護衛成功が分かります %#v %v", pushed.Event, err)
	}
	if e := eventsOfType(g, dead, "attack")[1]; e.ToIdx == nil || !*e.Guarded {
		t.Error("神視点に護衛の詳細がありません")
	}

	// 保存・再読込後は終了済みなので、詳細が残る。
	g.room.Status, g.room.finishedAt = StatusFinished, g.room.Events[0].CreatedAt
	dir := t.TempDir()
	m := &Manager{archiveDir: dir}
	if err := m.saveReplay(g.room); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIWOLF_REPLAY_DIR", dir)
	loaded := &Manager{rooms: map[string]*Room{}}
	if err := loaded.InitArchive(); err != nil {
		t.Fatal(err)
	}
	events, _ := loaded.History(loaded.rooms[g.room.ID], nil, 0)
	if len(events) != 2 || events[1].ToIdx == nil || !*events[1].Guarded {
		t.Fatalf("保存した詳細が失われました %#v", events)
	}
}

func TestMediumResultWithoutMediumIsNotPublic(t *testing.T) {
	g, alive, dead := visibilityRoom(false)
	g.OnExecute("g", 1, &model.AgentView{Idx: 2, Role: model.R_WEREWOLF}, model.GameState{})
	if len(eventsOfType(g, alive, "medium_result")) != 0 || len(eventsOfType(g, nil, "medium_result")) != 0 {
		t.Fatal("霊媒師がいない村で霊媒結果が公開されました")
	}
	if len(eventsOfType(g, dead, "medium_result")) != 1 {
		t.Fatal("神視点には見える必要があります")
	}
}

func TestDeathPerspectiveHistoryAndStream(t *testing.T) {
	for _, role := range []string{"WEREWOLF", "MEDIUM", "VILLAGER"} {
		t.Run(role, func(t *testing.T) {
			g, owner, _ := visibilityRoom(false)
			r := g.room
			r.Seats[0].Role = role
			r.Seats[1].Role = "WEREWOLF"
			secret := func() {
				g.append(&Event{Type: "whisper", RoleOnly: "WEREWOLF"})
				g.append(&Event{Type: "medium_result", OnlyIdx: r.idxOfRole("MEDIUM")})
			}
			secret()
			g.OnExecute("", 1, &model.AgentView{Idx: 1}, model.GameState{})
			ch, cancel, _ := g.manager.Subscribe(r, owner)
			defer cancel()
			secret()
			g.OnOwnerMessage("", 1, model.AgentView{Idx: 1}, "死亡後")
			if len(ch) != 0 {
				t.Fatal("死亡後の秘密が配信されました")
			}
			g.OnDayStatus("", 2, []model.AgentStatus{{Idx: 1, Status: "DEAD"}})
			for len(ch) > 0 {
				<-ch
			}
			for _, mode := range []string{"", "god", "player"} {
				if mode != "" {
					if err := g.manager.SetPerspective(r, owner, mode); err != nil {
						t.Fatal(err)
					}
					if len(ch) != 1 {
						t.Fatal("視点更新の通知がありません")
					}
					<-ch
				}
				out := r.ProjectWithPrivate(owner)
				viewer := out["viewer"].(map[string]any)
				priv := out["private_agent"].(map[string]any)
				knowledge := priv["knowledge"].(map[string]any)
				god := mode == "god"
				if (viewer["view_mode"] == "omniscient") != god || (priv["god_roles"] != nil) != god || viewer["can_switch_perspective"] != true || out["seats"].([]map[string]any)[0]["role"] != role {
					t.Fatal(out)
				}
				if (knowledge["allies"] != nil) != (role == "WEREWOLF") {
					t.Fatal(knowledge)
				}
				if role == "MEDIUM" && len(knowledge["medium_results"].([]map[string]any)) != 1 {
					t.Fatal(knowledge)
				}
				whispers, results := 0, 0
				if god {
					whispers, results = 2, 3
				} else if role == "WEREWOLF" {
					whispers = 1
				} else if role == "MEDIUM" {
					results = 1
				}
				if len(eventsOfType(g, owner, "whisper")) != whispers || len(eventsOfType(g, owner, "medium_result")) != results || len(eventsOfType(g, owner, "execute")) != 1 {
					t.Fatal(mode)
				}
			}
			r.Status = StatusFinished
			if role == "VILLAGER" && len(r.PrivateView(owner)["knowledge"].(map[string]any)) != 0 {
				t.Fatal("終了後に村人の知識が増えました")
			}
		})
	}
}

func TestDayStatusDeathAndAdvice(t *testing.T) {
	g, s, _ := visibilityRoom(true)
	seat := g.room.Seats[0]
	seat.Inbox = model.NewOwnerInbox()
	seat.Role = "SEER"
	for range 2 {
		if err := g.manager.SendAdvice(g.room, s, "助言"); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{0, 2} {
		a := g.room.PrivateView(s)["advice"].(map[string]int)
		if a["sent"] != 2 || a["delivered"] != n || a["remaining"] != 48 {
			t.Fatal(a)
		}
		seat.Inbox.Drain()
	}
	g.append(&Event{Type: "divine_result", OnlyIdx: []int{1}})
	g.OnDayStatus("", 2, []model.AgentStatus{{Idx: 1, Status: "DEAD"}})
	g.append(&Event{Type: "divine_result", OnlyIdx: []int{1}})
	if len(eventsOfType(g, s, "divine_result")) != 1 {
		t.Fatal("死亡後の占い結果が見えます")
	}
}
