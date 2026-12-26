package rental

import (
	"slices"
	"sort"
)

// dayRecord は1日分の結果。判定結果は自席の役職にだけ届く。
type dayRecord struct {
	Day            int      `json:"day"`
	DivineResult   *judgeIn `json:"-"`
	MediumResult   *judgeIn `json:"-"`
	ExecutedAgent  string   `json:"executed_agent,omitempty"`
	AttackedAgent  string   `json:"attacked_agent,omitempty"`
	VoteList       []voteIn `json:"vote_list,omitempty"`
	AttackVoteList []voteIn `json:"attack_vote_list,omitempty"`
}

// recordHistoryLocked は w.mu 保持中に呼ぶ。同じ日の再受信は上書きするので重複しない。
func (w *worker) recordHistoryLocked(info *infoIn) {
	update := func(day int, apply func(*dayRecord)) {
		if w.history == nil {
			w.history = map[int]dayRecord{}
		}
		r := w.history[day]
		r.Day = day
		apply(&r)
		w.history[day] = r
	}
	if j := info.DivineResult; j != nil {
		update(j.Day, func(r *dayRecord) { r.DivineResult = j })
	}
	if j := info.MediumResult; j != nil {
		update(j.Day, func(r *dayRecord) { r.MediumResult = j })
	}
	// 再投票があってもサーバが送るのは確定した回だけなので、日ごとに置き換える。
	if votes := info.VoteList; len(votes) > 0 {
		update(votes[0].Day, func(r *dayRecord) { r.VoteList = votes })
	}
	if votes := info.AttackVoteList; len(votes) > 0 {
		update(votes[0].Day, func(r *dayRecord) { r.AttackVoteList = votes })
	}
	// 追放・襲撃には日付が無く、常に前日の結果が届く。
	if name := agentName(info.ExecutedAgent); name != "" && info.Day > 0 {
		update(info.Day-1, func(r *dayRecord) { r.ExecutedAgent = name })
	}
	if name := agentName(info.AttackedAgent); name != "" && info.Day > 0 {
		update(info.Day-1, func(r *dayRecord) { r.AttackedAgent = name })
	}
}

// historyLocked は日付順の写しを返す。w.mu 保持中に呼ぶ。
func (w *worker) historyLocked() []dayRecord {
	out := make([]dayRecord, 0, len(w.history))
	for _, r := range w.history {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return slices.Clip(out)
}
