package logic

import (
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/stretchr/testify/assert"
)

func ptr[T any](v T) *T { return &v }

func newTestSession(ts *model.TalkSetting) (*CommunicationSession, *model.Agent) {
	agent := &model.Agent{GameName: "Agent[01]"}
	return &CommunicationSession{
		game:            &Game{id: "test", agents: []*model.Agent{agent}},
		talkSetting:     ts,
		remainLengthMap: map[*model.Agent]int{},
	}, agent
}

// per_agent と base_length が両方無効（-1 → nil）かつ per_talk も無効の場合、
// 文字数制限が一切ないので本文はそのまま通る必要がある。
// 修正前は本文が空文字に組み立て直されて OVER に置換されていた。
func TestProcessTextBothLengthLimitsDisabled(t *testing.T) {
	ts := &model.TalkSetting{}
	s, agent := newTestSession(ts)

	got := s.processText(agent, "Hello World!")
	assert.Equal(t, "Hello World!", got)
}

// per_agent と base_length は無効だが per_talk のみ有効な場合、
// 本文が消えずに per_talk の範囲で切り詰められる必要がある。
func TestProcessTextBothLengthLimitsDisabledWithPerTalk(t *testing.T) {
	ts := &model.TalkSetting{}
	ts.MaxLength.CountInWord = ptr(false)
	ts.MaxLength.CountSpaces = ptr(true)
	ts.MaxLength.PerTalk = ptr(5)
	s, agent := newTestSession(ts)

	got := s.processText(agent, "abcdefgh")
	assert.Equal(t, "abcde", got)
}

// base_length が有効な場合の既存挙動が変わっていないことを確認する（回帰防止）。
// この経路では commonText が必ず TrimLength で上書きされるため、
// 初期値変更による副作用がないことを保証する。
func TestProcessTextBaseLengthUnaffectedByFix(t *testing.T) {
	ts := &model.TalkSetting{}
	ts.MaxLength.CountInWord = ptr(false)
	ts.MaxLength.CountSpaces = ptr(true)
	ts.MaxLength.BaseLength = ptr(5)
	s, agent := newTestSession(ts)

	got := s.processText(agent, "abcdefgh")
	assert.Equal(t, "abcde", got)
}

// issue#39: count_spaces:false で per_talk を使い切った場合、
// メンション後半は空になりメンション自体は残ること。
func TestProcessTextMentionAfterTrimmedWhenPerTalkExhausted(t *testing.T) {
	talker := &model.Agent{Idx: 1, GameName: "Agent[01]"}
	other := &model.Agent{Idx: 2, GameName: "Agent[02]"}
	ts := &model.TalkSetting{}
	ts.MaxLength.CountInWord = ptr(false)
	ts.MaxLength.CountSpaces = ptr(false)
	ts.MaxLength.PerAgent = ptr(100)
	ts.MaxLength.MentionLength = ptr(100)
	ts.MaxLength.PerTalk = ptr(5)
	s := &CommunicationSession{
		game:            &Game{id: "test", agents: []*model.Agent{talker, other}},
		talkSetting:     ts,
		remainCountMap:  map[*model.Agent]int{talker: 10},
		remainLengthMap: map[*model.Agent]int{talker: 100},
		remainSkipMap:   map[*model.Agent]int{talker: 3},
	}

	got := s.processText(talker, "hello @Agent[02] world")
	assert.Equal(t, "hello  @Agent[02] ", got)
}

// issue#39: count_spaces:false で per_agent の残りが0の場合、
// メンション後半は mention_length の範囲に切り詰められること。
func TestProcessTextMentionAfterTrimmedWhenPerAgentExhausted(t *testing.T) {
	talker := &model.Agent{Idx: 1, GameName: "Agent[01]"}
	other := &model.Agent{Idx: 2, GameName: "Agent[02]"}
	ts := &model.TalkSetting{}
	ts.MaxLength.CountInWord = ptr(false)
	ts.MaxLength.CountSpaces = ptr(false)
	ts.MaxLength.BaseLength = ptr(5)
	ts.MaxLength.MentionLength = ptr(3)
	ts.MaxLength.PerAgent = ptr(0)
	s := &CommunicationSession{
		game:            &Game{id: "test", agents: []*model.Agent{talker, other}},
		talkSetting:     ts,
		remainCountMap:  map[*model.Agent]int{talker: 10},
		remainLengthMap: map[*model.Agent]int{talker: 0},
		remainSkipMap:   map[*model.Agent]int{talker: 3},
	}

	got := s.processText(talker, "hi @Agent[02] helloworld")
	assert.Equal(t, "hi  @Agent[02]  hel", got)
}

// issue#40: 空の発言がOverに置換された場合、そのフェーズの残り発言回数が0になり、
// 残りスキップ回数はリセットされないこと。
func TestBuildTalkEmptyBecomesOverAndZeroesRemain(t *testing.T) {
	agent := &model.Agent{Idx: 1, GameName: "Agent[01]"}
	ts := &model.TalkSetting{}
	ts.MaxSkip = 3
	gs := model.NewInitializeGameStatus([]*model.Agent{agent})
	g := &Game{id: "test", agents: []*model.Agent{agent}, gameStatuses: map[int]*model.GameStatus{0: &gs}}
	s := &CommunicationSession{
		game:            g,
		request:         model.R_TALK,
		talkSetting:     ts,
		remainCountMap:  map[*model.Agent]int{agent: 5},
		remainLengthMap: map[*model.Agent]int{},
		remainSkipMap:   map[*model.Agent]int{agent: 1},
	}

	talk := s.buildTalk(agent, "", 0, time.Now())
	assert.Equal(t, model.T_OVER, talk.Text)
	assert.Equal(t, 0, s.remainCountMap[agent])
	assert.Equal(t, 1, s.remainSkipMap[agent])
}

// issue#76: 同じ位置に複数のエージェント名が一致する場合、最長の名前が選ばれること。
func TestProcessTextMentionLongestMatch(t *testing.T) {
	talker := &model.Agent{Idx: 1, GameName: "speaker"}
	short := &model.Agent{Idx: 2, GameName: "同名"}
	long := &model.Agent{Idx: 3, GameName: "同名-4"}

	newSession := func(others ...*model.Agent) *CommunicationSession {
		ts := &model.TalkSetting{}
		ts.MaxLength.CountInWord = ptr(false)
		ts.MaxLength.CountSpaces = ptr(true)
		ts.MaxLength.PerAgent = ptr(100)
		ts.MaxLength.MentionLength = ptr(100)
		return &CommunicationSession{
			game:            &Game{id: "test", agents: append([]*model.Agent{talker}, others...)},
			talkSetting:     ts,
			remainCountMap:  map[*model.Agent]int{talker: 10},
			remainLengthMap: map[*model.Agent]int{talker: 100},
			remainSkipMap:   map[*model.Agent]int{talker: 3},
		}
	}
	// エージェントの並び順に依らず @同名-4 がメンションとして選ばれる
	for _, order := range [][]*model.Agent{{short, long}, {long, short}} {
		s := newSession(order...)
		got := s.processText(talker, "ねえ@同名-4 どう思う")
		assert.Equal(t, "ねえ @同名-4  どう思う", got)
	}
}

// issue#77: 発言回数が残っていても残り文字数が0以下なら発言終了とみなすこと。
func TestAllAgentsDoneConsidersRemainLength(t *testing.T) {
	agent := &model.Agent{Idx: 1, GameName: "Agent[01]"}
	s := &CommunicationSession{
		game:            &Game{id: "test", agents: []*model.Agent{agent}},
		request:         model.R_TALK,
		agents:          []*model.Agent{agent},
		talkSetting:     &model.TalkSetting{},
		remainCountMap:  map[*model.Agent]int{agent: 3},
		remainLengthMap: map[*model.Agent]int{agent: 0},
		remainSkipMap:   map[*model.Agent]int{agent: 3},
	}
	assert.True(t, s.allAgentsDone())
	s.remainLengthMap[agent] = 10
	assert.False(t, s.allAgentsDone())
	agent.HasError = true
	assert.True(t, s.allAgentsDone())
}

// issue#78: 発言回数・文字数・スキップ回数の残りはフェーズごとに初期化されること。
// 前のフェーズで使い切っても、次のフェーズでは設定値に戻る。
func TestSessionLimitsResetPerPhase(t *testing.T) {
	agents := []*model.Agent{
		{Idx: 1, GameName: "Agent[01]"},
		{Idx: 2, GameName: "Agent[02]"},
	}
	g := newTestGame(agents, nil, nil, &trackingObserver{})
	setting := &model.Setting{AgentCount: 2}
	setting.Talk.MaxCount.PerAgent = 4
	setting.Talk.MaxSkip = 2
	setting.Talk.MaxLength.PerAgent = ptr(50)
	g.setting = model.NewSettingView(setting)

	s1 := newCommunicationSession(g, model.R_TALK, agents)
	if !assert.NotNil(t, s1) {
		return
	}
	s1.remainCountMap[agents[0]] = 0
	s1.remainLengthMap[agents[0]] = 0
	s1.remainSkipMap[agents[0]] = 0
	s1.cleanup()

	s2 := newCommunicationSession(g, model.R_TALK, agents)
	if !assert.NotNil(t, s2) {
		return
	}
	defer s2.cleanup()
	assert.Equal(t, 4, s2.remainCountMap[agents[0]])
	assert.Equal(t, 50, s2.remainLengthMap[agents[0]])
	assert.Equal(t, 2, s2.remainSkipMap[agents[0]])
}
