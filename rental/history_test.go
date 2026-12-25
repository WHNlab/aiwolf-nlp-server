package rental

import (
	"encoding/json"
	"strings"
	"testing"
)

func promptOf(t *testing.T, w *worker) (promptInput, string) {
	t.Helper()
	input, _, err := buildPrompt(w, "TALK")
	if err != nil {
		t.Fatal(err)
	}
	var in promptInput
	if err := json.Unmarshal([]byte(input[1].Content), &in); err != nil {
		t.Fatal(err)
	}
	return in, input[1].Content
}

func dayPacket(day int, role, target string) *packetIn {
	name, _ := json.Marshal(target)
	self, _ := json.Marshal("自分")
	return &packetIn{Request: "DAILY_INITIALIZE", Info: &infoIn{
		Day: day, Agent: self, RoleMap: map[string]string{"自分": role},
		DivineResult:  &judgeIn{Day: day - 1, Agent: "自分", Target: target, Result: "HUMAN"},
		ExecutedAgent: name,
		VoteList:      []voteIn{{Day: day - 1, Agent: "自分", Target: target}},
	}}
}

func TestPastResultsAccumulateWithoutDuplicates(t *testing.T) {
	w := newTestWorker(t, nil)
	w.handle(dayPacket(1, "SEER", "甲"))
	w.handle(dayPacket(1, "SEER", "甲"))
	w.handle(dayPacket(2, "SEER", "乙"))
	in, _ := promptOf(t, w)
	if len(in.DivineResults) != 2 || in.DivineResults[0].Target != "甲" || len(in.History) != 2 {
		t.Fatalf("履歴が不正です: %+v %+v", in.DivineResults, in.History)
	}
	if h := in.History[0]; h.Day != 0 || h.ExecutedAgent != "甲" || len(h.VoteList) != 1 {
		t.Fatalf("初日の記録が不正です: %+v", h)
	}
	w.handle(&packetIn{Request: "INITIALIZE", Info: &infoIn{}})
	if in, _ := promptOf(t, w); len(in.History) != 0 || len(in.DivineResults) != 0 {
		t.Fatal("ゲーム開始時に履歴が消えていません")
	}
}

func TestAttackVotesStayHiddenFromNonWerewolf(t *testing.T) {
	for role, want := range map[string]int{"VILLAGER": 0, "WEREWOLF": 1} {
		w := newTestWorker(t, nil)
		p := dayPacket(1, role, "甲")
		p.Info.AttackVoteList = []voteIn{{Agent: "狼", Target: "甲"}}
		w.handle(p)
		if in, _ := promptOf(t, w); len(in.History[0].AttackVoteList) != want {
			t.Errorf("%sの襲撃投票が不正です", role)
		}
	}
}

func TestOwnResultsOutliveTalkHistory(t *testing.T) {
	w := newTestWorker(t, nil)
	w.handle(dayPacket(1, "SEER", "甲"))
	// 他の可変項目をすべて削らないと収まらない大きさにする。
	w.info.StatusMap = map[string]string{strings.Repeat("x", maxPromptBytes-600): "DEAD"}
	for range maxHistoryLines {
		w.talks = append(w.talks, talkIn{Text: strings.Repeat("長", 200)})
	}
	in, raw := promptOf(t, w)
	if len(raw) > maxPromptBytes || len(in.RecentTalks) > 1 || len(in.DivineResults) != 1 {
		t.Fatalf("削減順が不正です: talks=%d results=%d", len(in.RecentTalks), len(in.DivineResults))
	}
}
