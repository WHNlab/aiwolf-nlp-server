package logic

import (
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

// #82
func TestGameStateDoesNotExposeAgentProfile(t *testing.T) {
	description := "説明"
	agent := &model.Agent{Idx: 1, Profile: &model.Profile{AvatarURL: "avatar"}, ProfileDescription: &description}
	status := model.NewInitializeGameStatus([]*model.Agent{agent})
	g := &Game{agents: []*model.Agent{agent}, gameStatuses: map[int]*model.GameStatus{0: &status}}

	state := g.gameState()
	*state.Agents[0].Avatar = "changed"
	*state.Agents[0].Profile = "changed"

	if agent.Profile.AvatarURL != "avatar" || *agent.ProfileDescription != "説明" {
		t.Errorf("ゲーム側の値が書き換わりました: %q %q", agent.Profile.AvatarURL, *agent.ProfileDescription)
	}
}
