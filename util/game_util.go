package util

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

func CountAliveTeams(statusMap map[*model.Agent]model.Status) (int, int) {
	var humans, werewolfs int
	for agent, status := range statusMap {
		if status == model.S_ALIVE {
			switch agent.Role.Species {
			case model.S_HUMAN:
				humans++
			case model.S_WEREWOLF:
				werewolfs++
			}
		}
	}
	return humans, werewolfs
}

func CalcWinSideTeam(statusMap map[*model.Agent]model.Status) model.Team {
	humans, werewolfs := CountAliveTeams(statusMap)
	if humans <= werewolfs {
		return model.T_WEREWOLF
	}
	if werewolfs == 0 {
		return model.T_VILLAGER
	}
	return model.T_NONE
}

func CalcHasErrorAgents(agents []*model.Agent) int {
	var count int
	for _, a := range agents {
		if a.HasError {
			count++
		}
	}
	return count
}

func GetRoleMap(agents []*model.Agent) map[*model.Agent]model.Role {
	roleMap := make(map[*model.Agent]model.Role)
	for _, a := range agents {
		roleMap[a] = a.Role
	}
	return roleMap
}

func CreateAgents(conns []model.Connection, roles map[model.Role]int) []*model.Agent {
	shuffled := shuffledRoles(roles, len(conns))
	agents := make([]*model.Agent, 0, len(conns))
	for i, conn := range conns {
		agent := model.NewAgent(i+1, shuffled[i], conn)
		agents = append(agents, agent)
	}
	applyUniqueBotNames(agents)
	return agents
}

func CreateAgentsWithProfiles(conns []model.Connection, roles map[model.Role]int, profiles []model.Profile, encoding map[string]string) []*model.Agent {
	shuffled := shuffledRoles(roles, len(conns))
	agents := make([]*model.Agent, 0, len(conns))

	// 呼び出し元と共有するprofilesスライスを破壊しないようコピーをシャッフルする。
	// 共有のままだと並行するゲーム同士でプロファイル割り当てが壊れる。
	profilesCopy := slices.Clone(profiles)
	rand.Shuffle(len(profilesCopy), func(i, j int) { profilesCopy[i], profilesCopy[j] = profilesCopy[j], profilesCopy[i] })

	for i, conn := range conns {
		agent := model.NewAgentWithProfile(i+1, shuffled[i], conn, profilesCopy[i], encoding)
		agents = append(agents, agent)
	}
	applyUniqueBotNames(agents)
	return agents
}

// shuffledRoles は役職を人数分並べてシャッフルしたスライスを返す。
// マップ走査順を乱数の代わりにすると役職が位置に偏るため、明示的にシャッフルする。
// 役職の合計が接続数に満たない分は村人で埋める（従来のフォールバックを維持）。
func shuffledRoles(roles map[model.Role]int, count int) []model.Role {
	list := make([]model.Role, 0, count)
	for role, n := range roles {
		for range n {
			list = append(list, role)
		}
	}
	for len(list) < count {
		list = append(list, model.R_VILLAGER)
	}
	rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	return list
}

// roleConnPair は役職と接続の組。マッチ最適化の役職別接続を平たくして混ぜるために使う。
type roleConnPair struct {
	role model.Role
	conn model.Connection
}

// shuffledRoleConnPairs は役職ごとにまとまった接続を平坦化してシャッフルする。
// このまま番号を振ると同役職が連番になり、エージェント番号から役職を推測できるため。
func shuffledRoleConnPairs(roleMapConns map[model.Role][]model.Connection) []roleConnPair {
	pairs := make([]roleConnPair, 0)
	for role, conns := range roleMapConns {
		for _, conn := range conns {
			pairs = append(pairs, roleConnPair{role: role, conn: conn})
		}
	}
	rand.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
	return pairs
}

func CreateAgentsWithRole(roleMapConns map[model.Role][]model.Connection) []*model.Agent {
	pairs := shuffledRoleConnPairs(roleMapConns)
	agents := make([]*model.Agent, 0, len(pairs))
	for i, p := range pairs {
		agent := model.NewAgent(i+1, p.role, p.conn)
		agents = append(agents, agent)
	}
	applyUniqueBotNames(agents)
	return agents
}

// applyUniqueBotNames はプロフィール名との衝突を避け、Web席のBot名をゲーム全体で一意にする。
func applyUniqueBotNames(agents []*model.Agent) {
	used := make(map[string]bool, len(agents))
	for _, a := range agents {
		if a.BotName != "" {
			continue
		}
		used[a.GameName] = true
	}
	for _, a := range agents {
		if a.BotName == "" {
			continue
		}
		name := a.BotName
		if used[name] {
			suffix := fmt.Sprintf("-%d", a.Idx)
			base := []rune(name)
			limit := model.MaxBotNameLength - len([]rune(suffix))
			if len(base) > limit {
				base = base[:limit]
			}
			name = string(base) + suffix
		}
		for n := 2; used[name]; n++ {
			suffix := fmt.Sprintf("-%d-%d", a.Idx, n)
			base := []rune(a.BotName)
			limit := model.MaxBotNameLength - len([]rune(suffix))
			if len(base) > limit {
				base = base[:limit]
			}
			name = string(base) + suffix
		}
		a.GameName = name
		used[name] = true
	}
}

func CreateAgentsWithRoleAndProfile(roleMapConns map[model.Role][]model.Connection, profiles []model.Profile, encoding map[string]string) []*model.Agent {
	pairs := shuffledRoleConnPairs(roleMapConns)
	agents := make([]*model.Agent, 0, len(pairs))

	// 呼び出し元と共有するprofilesスライスを破壊しないようコピーをシャッフルする。
	profilesCopy := slices.Clone(profiles)
	rand.Shuffle(len(profilesCopy), func(i, j int) { profilesCopy[i], profilesCopy[j] = profilesCopy[j], profilesCopy[i] })

	for i, p := range pairs {
		profile := profilesCopy[i]
		agent := model.NewAgentWithProfile(i+1, p.role, p.conn, profile, encoding)
		agents = append(agents, agent)
	}
	applyUniqueBotNames(agents)
	return agents
}

// GetCandidates は最多票の対象を返す。Voteに格納されたエージェントはコピーなので、
// HasErrorなどの変化でキーがずれないようIdxで数え、正規のエージェントを返す。
func GetCandidates(votes []model.Vote, agents []*model.Agent, condition func(model.Vote) bool) []*model.Agent {
	counter := make(map[int]int)
	for _, vote := range votes {
		if condition(vote) {
			counter[vote.Target.Idx]++
		}
	}
	var max int
	for _, count := range counter {
		if count > max {
			max = count
		}
	}
	candidates := make([]*model.Agent, 0)
	for _, agent := range agents {
		if count, exists := counter[agent.Idx]; exists && count == max {
			candidates = append(candidates, agent)
		}
	}
	return candidates
}

func CountLength(text string, inWord bool, countSpaces bool) int {
	if inWord {
		return len(strings.Fields(text))
	}
	if countSpaces {
		return utf8.RuneCountInString(text)
	}

	words := strings.Fields(text)
	return utf8.RuneCountInString(strings.Join(words, ""))
}

func TrimLength(text string, length int, inWord bool, countSpaces bool) string {
	// 残り文字数が負になるとスライス境界でpanicするため、先に潰す
	if length <= 0 {
		return ""
	}
	if inWord {
		return trimByWords(text, length)
	}

	currentLength := CountLength(text, inWord, countSpaces)
	if currentLength <= length {
		return text
	}

	if countSpaces {
		return trimByRunes(text, length)
	}

	return trimByNonSpaceCount(text, length)
}

func trimByWords(text string, maxWords int) string {
	words := strings.Fields(text)
	if len(words) <= maxWords {
		return text
	}
	return strings.Join(words[:maxWords], " ")
}

func trimByRunes(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes])
}

func trimByNonSpaceCount(text string, maxNonSpaceChars int) string {
	// 0以下だとカウンタが閾値に届かず全文が返るため、ここでも空文字に潰す
	if maxNonSpaceChars <= 0 {
		return ""
	}
	runes := []rune(text)
	nonSpaceCount := 0

	for i, r := range runes {
		if !unicode.IsSpace(r) {
			nonSpaceCount++
			if nonSpaceCount == maxNonSpaceChars {
				return string(runes[:i+1])
			}
		}
	}

	return text
}
