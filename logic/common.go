package logic

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
)

func (g *Game) findTargetByRequest(agent *model.Agent, request model.Request) (*model.Agent, error) {
	name, err := g.requestToAgent(agent, request)
	if err != nil {
		return nil, err
	}
	target := util.FindAgentByName(g.agents, name)
	if target == nil {
		return nil, errors.New("対象エージェントが見つかりません")
	}
	slog.Info("対象エージェントを受信しました", "id", g.id, "agent", agent.String(), "target", target.String())
	return target, nil
}

// Idxのコピーから正規のエージェントを引く。Vote等に入るエージェントは値コピーで、
// StatusMapのポインタキーとは一致しないため。
func (g *Game) agentByIdx(idx int) *model.Agent {
	for _, a := range g.agents {
		if a.Idx == idx {
			return a
		}
	}
	return nil
}

func (g *Game) closeAllAgents() {
	for _, agent := range g.agents {
		// 1体のクローズ失敗で残りを閉じ損なわないよう個別にrecoverする
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("エージェントのクローズに失敗しました", "id", g.id, "panic", r)
				}
			}()
			agent.Close()
		}()
	}
}

func (g *Game) requestToEveryone(request model.Request) {
	for _, agent := range g.agents {
		g.requestToAgent(agent, request)
	}
}

func (g *Game) buildInfo(agent *model.Agent) model.Info {
	info := model.Info{
		GameID: g.id,
		Day:    g.currentDay,
		Agent:  agent,
	}
	// ルーム参加のAIには視点解放用のキーフレーズを毎パケット同梱する。
	// キーフレーズはAIが所有者へ個別に伝える前提で、ゲーム内の公開情報には混ざらない。
	if agent.KeyPhrase != "" {
		info.KeyPhrase = agent.KeyPhrase
	}
	// 所有者からの助言を送信直前に取り出して同梱する。
	if agent.OwnerInbox != nil {
		if msgs := agent.OwnerInbox.Drain(); len(msgs) > 0 {
			info.OwnerMessages = msgs
		}
	}
	gameStatus := g.getCurrentGameStatus()
	lastGameStatus := g.gameStatuses[g.currentDay-1]
	if lastGameStatus != nil {
		if lastGameStatus.MediumResult != nil && agent.Role == model.R_MEDIUM {
			info.MediumResult = lastGameStatus.MediumResult
		}
		if lastGameStatus.DivineResult != nil && agent.Role == model.R_SEER {
			info.DivineResult = lastGameStatus.DivineResult
		}
		if lastGameStatus.ExecutedAgent != nil {
			info.ExecutedAgent = lastGameStatus.ExecutedAgent
		}
		if lastGameStatus.AttackedAgent != nil {
			info.AttackedAgent = lastGameStatus.AttackedAgent
		}
		if g.setting.VoteVisibility() {
			info.VoteList = lastGameStatus.Votes
		}
		if g.setting.VoteVisibility() && agent.Role == model.R_WEREWOLF {
			info.AttackVoteList = lastGameStatus.AttackVotes
		}
	}
	info.TalkList = gameStatus.Talks
	if agent.Role == model.R_WEREWOLF {
		info.WhisperList = gameStatus.Whispers
	}
	info.StatusMap = gameStatus.StatusMap
	roleMap := make(map[*model.Agent]model.Role)
	roleMap[agent] = agent.Role
	if agent.Role == model.R_WEREWOLF {
		for a := range gameStatus.StatusMap {
			if a.Role == model.R_WEREWOLF {
				roleMap[a] = a.Role
			}
		}
	}
	info.RoleMap = roleMap
	if gameStatus.RemainCountMap != nil {
		count := (*gameStatus.RemainCountMap)[agent]
		info.RemainCount = &count
	}
	if gameStatus.RemainLengthMap != nil {
		if value, exists := (*gameStatus.RemainLengthMap)[agent]; exists {
			info.RemainLength = &value
		}
	}
	if gameStatus.RemainSkipMap != nil {
		count := (*gameStatus.RemainSkipMap)[agent]
		info.RemainSkip = &count
	}
	return info
}

func (g *Game) requestToAgent(agent *model.Agent, request model.Request) (string, error) {
	text, _, err := g.requestWithExpression(agent, request)
	return text, err
}

func (g *Game) requestWithExpression(agent *model.Agent, request model.Request) (string, string, error) {
	info := g.buildInfo(agent)
	var packet model.Packet
	switch request {
	case model.R_NAME:
		packet = model.Packet{Request: &request}
	case model.R_INITIALIZE, model.R_DAILY_INITIALIZE:
		g.resetLastIdxMaps()
		packet = model.Packet{Request: &request, Info: &info, Setting: g.setting.Snapshot()}
		if request == model.R_INITIALIZE {
			packet.Info.Profile = agent.ProfileDescription
			packet.Info.ViewerURL = agent.ViewerURL
		}
	case model.R_VOTE, model.R_DIVINE, model.R_GUARD:
		packet = model.Packet{Request: &request, Info: &info}
	case model.R_DAILY_FINISH, model.R_TALK, model.R_WHISPER, model.R_ATTACK:
		packet = model.Packet{Request: &request, Info: &info}
		// パケットに入れない履歴まで既読にすると、その差分が以後届かなくなるため個別に進める。
		if request == model.R_TALK || request == model.R_DAILY_FINISH {
			talks := unread(g.lastTalkIdxMap, agent, info.TalkList)
			packet.TalkHistory = &talks
		}
		if request == model.R_WHISPER || request == model.R_ATTACK || (request == model.R_DAILY_FINISH && agent.Role == model.R_WEREWOLF) {
			whispers := unread(g.lastWhisperIdxMap, agent, info.WhisperList)
			packet.WhisperHistory = &whispers
		}
	case model.R_FINISH:
		info.RoleMap = util.GetRoleMap(g.agents)
		packet = model.Packet{Request: &request, Info: &info}
	default:
		return "", "", errors.New("一致するリクエストがありません")
	}
	g.obs.OnRequest(g.id, agent.View(), observerRequest(packet))
	resp, err := agent.SendPacket(packet, g.ruleset.ActionTimeout(), g.ruleset.ResponseTimeout(), g.ruleset.AcceptableTimeout())
	// 個別相談を記録用の応答から分離し、メモは所有者用の通知だけへ送る。
	text, note, expression := parseAgentResponse(resp)
	g.obs.OnResponse(g.id, agent.View(), text, err)
	if err != nil {
		return text, "", err
	}
	if note != "" {
		g.obs.OnOwnerMessage(g.id, g.currentDay, agent.View(), note)
	}
	return text, expression, nil
}

// 対戦ログには非公開ルームのURLや席の認証情報、本人とAIの相談を含めない。
func observerRequest(packet model.Packet) json.RawMessage {
	if packet.Info != nil {
		info := *packet.Info
		info.ViewerURL = ""
		info.KeyPhrase = ""
		info.OwnerMessages = nil
		packet.Info = &info
	}
	data, _ := json.Marshal(packet)
	return data
}

// parseAgentResponse は拡張応答 {"response": "...", "note": "..."} を受け付ける。
// JSONオブジェクトが response か note のキーを1つでも持てば拡張形式とみなし、
// response が欠落・null・空・文字列以外なら空の応答とする。
// キー判定は encoding/json と同じ大文字小文字を区別しない一致に倣う。
func parseAgentResponse(resp string) (text, note, expression string) {
	trimmed := strings.TrimSpace(resp)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return resp, "", ""
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(resp), &raw); err != nil {
		return resp, "", ""
	}
	responseRaw, hasResponse := findJSONKey(raw, "response")
	noteRaw, hasNote := findJSONKey(raw, "note")
	if !hasResponse && !hasNote {
		return resp, "", ""
	}
	// 型の合わないフィールドは無視し、noteが本文へ漏れないようにする
	if hasResponse {
		_ = json.Unmarshal(responseRaw, &text)
	}
	if hasNote {
		_ = json.Unmarshal(noteRaw, &note)
	}
	if value, ok := findJSONKey(raw, "expression"); ok {
		if json.Unmarshal(value, &expression) != nil || !model.ValidExpression(expression) {
			expression = ""
		}
	}
	return text, note, expression
}

// findJSONKey は完全一致を優先し、次に大文字小文字を区別しない一致を探す。
func findJSONKey(raw map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	if v, ok := raw[key]; ok {
		return v, true
	}
	for k, v := range raw {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func (g *Game) resetLastIdxMaps() {
	g.lastTalkIdxMap = make(map[*model.Agent]int)
	g.lastWhisperIdxMap = make(map[*model.Agent]int)
}

// unread は未送信の履歴を切り出し、既読位置を進める。
// 応答のタイムアウトでも送信自体は済んでおり、書き込みに失敗した相手へは以後送らないため、送信前に進めてよい。
func unread(lastIdxMap map[*model.Agent]int, agent *model.Agent, talks []model.Talk) []model.Talk {
	lastIdx := lastIdxMap[agent]
	lastIdxMap[agent] = len(talks)
	return talks[lastIdx:]
}

func (g *Game) getCurrentGameStatus() *model.GameStatus {
	return g.gameStatuses[g.currentDay]
}

func (g *Game) getAliveAgents() []*model.Agent {
	return util.FilterAgents(g.agents, func(agent *model.Agent) bool {
		return g.isAlive(agent)
	})
}

func (g *Game) getAliveWerewolves() []*model.Agent {
	return util.FilterAgents(g.agents, func(agent *model.Agent) bool {
		return g.isAlive(agent) && agent.Role.Species == model.S_WEREWOLF
	})
}

func (g *Game) isAlive(agent *model.Agent) bool {
	return g.getCurrentGameStatus().StatusMap[agent] == model.S_ALIVE
}

// gameState は現時点のゲーム状態スナップショットを返す。realtime sink がこれから
// ブロードキャストパケットを組み立てる。
func (g *Game) gameState() model.GameState {
	agents := make([]model.BroadcastAgent, 0, len(g.agents))
	for _, a := range g.agents {
		agent := model.BroadcastAgent{
			Idx:     a.Idx,
			Team:    a.TeamName,
			Name:    a.GameName,
			Role:    a.Role.Name,
			IsAlive: g.isAlive(a),
		}
		// observer が書き換えてもゲーム側に及ばないよう、複製を渡す。
		if a.ProfileDescription != nil {
			description := *a.ProfileDescription
			agent.Profile = &description
		}
		if a.Profile != nil {
			avatar := a.Profile.AvatarURL
			agent.Avatar = &avatar
		}
		agents = append(agents, agent)
	}
	return model.GameState{Day: g.currentDay, IsDaytime: g.isDaytime, Agents: agents}
}

// agentStatuses は .log の status 行に使うエージェント単位の情報を返す。
func (g *Game) agentStatuses() []model.AgentStatus {
	statusMap := g.getCurrentGameStatus().StatusMap
	statuses := make([]model.AgentStatus, 0, len(g.agents))
	for _, agent := range g.agents {
		statuses = append(statuses, model.AgentStatus{
			Idx:          agent.Idx,
			Role:         agent.Role.Name,
			Status:       statusMap[agent].String(),
			OriginalName: agent.OriginalName,
			GameName:     agent.GameName,
		})
	}
	return statuses
}

func (g *Game) AgentViews() []model.AgentView {
	return model.ViewsOf(g.agents)
}

func (g *Game) IsFinished() bool {
	return g.isFinished.Load()
}
