package logic

import (
	"log/slog"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
)

func (g *Game) getAttackVotedCandidates(votes []model.Vote) []*model.Agent {
	return util.GetCandidates(votes, g.agents, func(vote model.Vote) bool {
		return vote.Target.Role != model.R_WEREWOLF
	})
}

func (g *Game) doAttack() {
	slog.Info("襲撃フェーズを開始します", "id", g.id, "day", g.currentDay)
	var attacked *model.Agent
	werewolfs := g.getAliveWerewolves()
	if len(werewolfs) > 0 {
		var candidates []*model.Agent
		for range g.setting.AttackVoteMaxCount() {
			g.executeAttackVote()
			candidates = g.getAttackVotedCandidates(g.getCurrentGameStatus().AttackVotes)
			if len(candidates) == 1 {
				attacked = candidates[0]
				break
			}
		}
		if attacked == nil && !g.setting.AttackVoteAllowNoTarget() && len(candidates) > 0 {
			attacked = util.SelectRandomAgent(candidates)
		}

		if attacked != nil && !g.isGuarded(attacked) {
			g.getCurrentGameStatus().StatusMap[attacked] = model.S_DEAD
			g.getCurrentGameStatus().AttackedAgent = attacked
			view := attacked.View()
			g.obs.OnAttack(g.id, g.currentDay, &view, false, g.gameState())
			slog.Info("襲撃結果を設定しました", "id", g.id, "agent", attacked.String())
		} else if attacked != nil {
			view := attacked.View()
			g.obs.OnAttack(g.id, g.currentDay, &view, true, g.gameState())
			slog.Info("護衛されたため、襲撃結果を設定しません", "id", g.id, "agent", attacked.String())
		} else {
			g.obs.OnAttack(g.id, g.currentDay, nil, false, g.gameState())
			slog.Info("襲撃対象がいないため、襲撃結果を設定しません", "id", g.id)
		}
	}
	slog.Info("襲撃フェーズを終了します", "id", g.id, "day", g.currentDay)
}

func (g *Game) isGuarded(attacked *model.Agent) bool {
	guard := g.getCurrentGameStatus().Guard
	if guard == nil {
		return false
	}
	// Guardに入るエージェントは値コピーなので、同一性はIdxで比較する
	return guard.Target.Idx == attacked.Idx && g.isAlive(g.agentByIdx(guard.Agent.Idx))
}
