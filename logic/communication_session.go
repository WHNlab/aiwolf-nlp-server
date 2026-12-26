package logic

import (
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
)

type CommunicationSession struct {
	game            *Game
	request         model.Request
	agents          []*model.Agent
	talkSetting     *model.TalkSetting
	talkList        *[]model.Talk
	remainCountMap  map[*model.Agent]int
	remainLengthMap map[*model.Agent]int
	remainSkipMap   map[*model.Agent]int
	idx             int
}

func newCommunicationSession(game *Game, request model.Request, agents []*model.Agent) *CommunicationSession {
	var talkSetting *model.TalkSetting
	var talkList *[]model.Talk

	switch request {
	case model.R_TALK:
		ts := game.setting.TalkSetting()
		talkSetting = &ts
		talkList = &game.getCurrentGameStatus().Talks
	case model.R_WHISPER:
		ts := game.setting.WhisperSetting()
		talkSetting = &ts
		talkList = &game.getCurrentGameStatus().Whispers
	default:
		return nil
	}

	// エージェントの可変フィールドでキーがずれないよう、値ではなくポインタをキーにする
	remainCountMap := make(map[*model.Agent]int)
	remainLengthMap := make(map[*model.Agent]int)
	remainSkipMap := make(map[*model.Agent]int)
	for _, agent := range agents {
		remainCountMap[agent] = talkSetting.MaxCount.PerAgent
		if talkSetting.MaxLength.PerAgent != nil {
			remainLengthMap[agent] = *talkSetting.MaxLength.PerAgent
		}
		remainSkipMap[agent] = talkSetting.MaxSkip
	}

	gs := game.getCurrentGameStatus()
	gs.RemainCountMap = &remainCountMap
	gs.RemainLengthMap = &remainLengthMap
	gs.RemainSkipMap = &remainSkipMap

	return &CommunicationSession{
		game:            game,
		request:         request,
		agents:          agents,
		talkSetting:     talkSetting,
		talkList:        talkList,
		remainCountMap:  remainCountMap,
		remainLengthMap: remainLengthMap,
		remainSkipMap:   remainSkipMap,
		idx:             len(*talkList),
	}
}

func (s *CommunicationSession) cleanup() {
	gs := s.game.getCurrentGameStatus()
	gs.RemainCountMap = nil
	gs.RemainLengthMap = nil
	gs.RemainSkipMap = nil
}

func (s *CommunicationSession) allAgentsDone() bool {
	for _, agent := range s.agents {
		// エラー状態に加えて発言回数・文字数の枯渇も発言不可とみなし、canAgentTalk で判定する
		if !agent.HasError && s.canAgentTalk(agent) {
			return false
		}
	}
	return true
}

func (s *CommunicationSession) canAgentTalk(agent *model.Agent) bool {
	if s.remainCountMap[agent] <= 0 {
		return false
	}
	if value, exists := s.remainLengthMap[agent]; exists {
		if value <= 0 {
			return false
		}
	}
	return true
}

func (s *CommunicationSession) processSkipOver(agent *model.Agent, text string) string {
	switch text {
	case model.T_SKIP:
		if s.remainSkipMap[agent] <= 0 {
			text = model.T_OVER
			slog.Warn("スキップ回数が上限に達したため、発言をオーバーに置換しました", "id", s.game.id, "agent", agent.String())
		} else {
			s.remainSkipMap[agent]--
			slog.Info("発言をスキップしました", "id", s.game.id, "agent", agent.String())
		}
	case model.T_FORCE_SKIP:
		text = model.T_SKIP
		slog.Warn("強制スキップが指定されたため、発言をスキップに置換しました", "id", s.game.id, "agent", agent.String())
	}

	if text != model.T_OVER && text != model.T_SKIP && text != model.T_FORCE_SKIP {
		s.remainSkipMap[agent] = s.talkSetting.MaxSkip
		slog.Info("発言がオーバーもしくはスキップではないため、スキップ回数をリセットしました", "id", s.game.id, "agent", agent.String())
	}

	if text == model.T_OVER {
		s.remainCountMap[agent] = 0
		slog.Info("発言がオーバーであるため、残り発言回数を0にしました", "id", s.game.id, "agent", agent.String())
	}

	return text
}

func (s *CommunicationSession) processText(agent *model.Agent, text string) string {
	if text == model.T_OVER || text == model.T_SKIP || text == model.T_FORCE_SKIP {
		return text
	}

	mention := ""
	// per_agent / base_length が両方無効な場合でも本文が失われないよう、
	// commonText は入力テキストで初期化する（下のブロックが走る場合は必ず上書きされる）
	commonText := text
	mentionText := ""

	if s.talkSetting.MaxLength.PerAgent != nil || s.talkSetting.MaxLength.BaseLength != nil {
		baseLength := 0
		if s.talkSetting.MaxLength.BaseLength != nil {
			baseLength = *s.talkSetting.MaxLength.BaseLength
		}

		mentionIdx := -1
		if s.talkSetting.MaxLength.MentionLength != nil {
			for _, a := range s.game.agents {
				if a == agent {
					continue
				}
				candidate := "@" + a.String()
				idx := strings.Index(text, candidate)
				// 同じ位置に短い名前も一致しうるため、最も手前かつ最長の一致を選ぶ
				if idx != -1 && (mentionIdx == -1 || idx < mentionIdx || (idx == mentionIdx && len(candidate) > len(mention))) {
					mention = candidate
					mentionIdx = idx
				}
			}
		}

		if mentionIdx != -1 {
			remainLength := baseLength
			if value, exists := s.remainLengthMap[agent]; exists {
				remainLength += value
			}
			mentionBefore := text[:mentionIdx]
			mentionAfter := text[mentionIdx+len(mention):]

			mention = " " + mention + " "

			commonText = util.TrimLength(mentionBefore, remainLength, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
			// コストは切り詰め後の本文から計算する。切り詰め前で計算すると
			// 残り文字数が負になり、後続のTrimLengthがpanicする。
			cost := util.CountLength(commonText, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces) - baseLength
			if cost > 0 {
				if _, exists := s.remainLengthMap[agent]; exists {
					s.remainLengthMap[agent] -= cost
				}
			}

			remainLength = *s.talkSetting.MaxLength.MentionLength
			if value, exists := s.remainLengthMap[agent]; exists {
				remainLength += value
			}
			mentionText = util.TrimLength(mentionAfter, remainLength, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
			mentionCost := util.CountLength(mentionText, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces) - *s.talkSetting.MaxLength.MentionLength
			if mentionCost > 0 {
				if _, exists := s.remainLengthMap[agent]; exists {
					s.remainLengthMap[agent] -= mentionCost
				}
			}
		} else {
			remainLength := baseLength
			if value, exists := s.remainLengthMap[agent]; exists {
				remainLength += value
			}
			commonText = util.TrimLength(text, remainLength, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
			cost := util.CountLength(commonText, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces) - baseLength
			if cost > 0 {
				if _, exists := s.remainLengthMap[agent]; exists {
					s.remainLengthMap[agent] -= cost
				}
			}
		}
	}

	if s.talkSetting.MaxLength.PerTalk != nil {
		commonLength := util.CountLength(commonText, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
		mentionLength := util.CountLength(mentionText, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
		totalLength := commonLength + mentionLength

		if totalLength > *s.talkSetting.MaxLength.PerTalk {
			if commonLength > *s.talkSetting.MaxLength.PerTalk {
				commonText = util.TrimLength(commonText, *s.talkSetting.MaxLength.PerTalk, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
				mention = ""
				mentionText = ""
			} else {
				mentionText = util.TrimLength(mentionText, *s.talkSetting.MaxLength.PerTalk-commonLength, *s.talkSetting.MaxLength.CountInWord, *s.talkSetting.MaxLength.CountSpaces)
			}
			slog.Warn("発言が最大文字数を超えたため、切り捨てました", "id", s.game.id, "agent", agent.String())
		}
	}

	text = commonText + mention + mentionText
	if utf8.RuneCountInString(text) == 0 {
		text = model.T_OVER
		slog.Warn("文字数が0のため、発言をオーバーに置換しました", "id", s.game.id, "agent", agent.String())
	}

	return text
}

func (s *CommunicationSession) buildTalk(agent *model.Agent, text string, turn int, talkTime time.Time) model.Talk {
	// 残り0回でもOverは受け付けるため、負の値にしない
	if s.remainCountMap[agent] > 0 {
		s.remainCountMap[agent]--
	}

	// 文字数処理を先に行い、空になってOverへ置換された場合も
	// 残り発言回数が0になるようprocessSkipOverは後に適用する
	if text != model.T_OVER && text != model.T_SKIP && text != model.T_FORCE_SKIP {
		text = s.processText(agent, text)
	}

	text = s.processSkipOver(agent, text)

	talk := model.Talk{
		Idx:   s.idx,
		Day:   s.game.getCurrentGameStatus().Day,
		Turn:  turn,
		Agent: *agent,
		Text:  text,
		Time:  talkTime,
	}
	s.idx++

	return talk
}

func (s *CommunicationSession) appendTalk(talk model.Talk) {
	*s.talkList = append(*s.talkList, talk)
}

func (s *CommunicationSession) logTalk(talk model.Talk) {
	var voiceID *int
	if talk.Agent.Profile != nil {
		v := talk.Agent.Profile.VoiceID
		voiceID = &v
	}
	s.game.obs.OnTalk(s.game.id, s.game.currentDay, s.request, talk.View(), voiceID, s.game.gameState())
}
