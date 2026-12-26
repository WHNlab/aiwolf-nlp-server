package logic

import (
	"log/slog"
	"math/rand"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

func (s *CommunicationSession) runTurnBased() {
	rand.Shuffle(len(s.agents), func(i, j int) {
		s.agents[i], s.agents[j] = s.agents[j], s.agents[i]
	})

	for i := range s.talkSetting.MaxCount.PerDay {
		cnt := false
		for _, agent := range s.agents {
			if !s.canAgentTalk(agent) {
				continue
			}
			var turnID string
			// 同じ TALK 要求でも夜間に設定されたものは公開の応答待ちにしない。
			if s.request == model.R_TALK && s.game.isDaytime {
				turnID = s.game.nextPublicTurnID()
				s.game.obs.OnPublicTurnStart(s.game.id, model.PublicTurnView{TurnID: turnID, AgentIdx: agent.Idx})
			}
			text, expression := s.game.getTalkWhisperText(agent, s.request)

			talk := s.buildTalk(agent, text, i, time.Now())
			talk.SetExpression(s.request, expression)
			s.appendTalk(talk)
			if talk.Text != model.T_OVER {
				cnt = true
			}
			s.logTalk(talk)
			if turnID != "" {
				s.game.obs.OnPublicTurnEnd(s.game.id, turnID)
			}
			slog.Info("発言を受信しました", "id", s.game.id, "agent", agent.String(), "text", talk.Text, "count", s.remainCountMap[agent], "length", s.remainLengthMap[agent], "skip", s.remainSkipMap[agent])
		}
		if !cnt {
			break
		}
	}
}

func (g *Game) getTalkWhisperText(agent *model.Agent, request model.Request) (string, string) {
	text, expression, err := g.requestWithExpression(agent, request)
	if text == model.T_FORCE_SKIP {
		text = model.T_SKIP
		slog.Warn("クライアントから強制スキップが指定されたため、発言をスキップに置換しました", "id", g.id, "agent", agent.String())
	}
	if err != nil {
		text = model.T_FORCE_SKIP
		slog.Warn("リクエストの送受信に失敗したため、発言をスキップに置換しました", "id", g.id, "agent", agent.String())
	}
	return text, expression
}
