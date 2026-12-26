package model

import (
	"encoding/json"

	"github.com/oklog/ulid/v2"
)

// MatchState はスケジュールされたマッチの状態。
// 進行中のマッチを候補から外し、同じ対戦の重複開始を防ぐために持つ。
type MatchState string

const (
	MatchStateScheduled  MatchState = "scheduled"
	MatchStateInProgress MatchState = "in_progress"
)

type MatchWeight struct {
	ID       string         `json:"id"`
	State    MatchState     `json:"state"`
	RoleIdxs map[Role][]int `json:"role_idxs"`
	Weight   float64        `json:"weight"`
}

func NewMatchWeight(roleIdxs map[Role][]int) MatchWeight {
	return MatchWeight{
		ID:       ulid.Make().String(),
		State:    MatchStateScheduled,
		RoleIdxs: roleIdxs,
		Weight:   1.0,
	}
}

// Equal は役職の構成だけを比較する。識別子・状態・重みは対象外。
// analyzer が対戦表の重複をこの比較で探すため、この意味は維持する。
func (mw MatchWeight) Equal(other MatchWeight) bool {
	if len(mw.RoleIdxs) != len(other.RoleIdxs) {
		return false
	}
	for role, idxs := range mw.RoleIdxs {
		targetIdxs, exists := other.RoleIdxs[role]
		if !exists || len(idxs) != len(targetIdxs) {
			return false
		}
		idxCount := make(map[int]int)
		for _, val := range idxs {
			idxCount[val]++
		}
		targetCount := make(map[int]int)
		for _, val := range targetIdxs {
			targetCount[val]++
		}
		if len(idxCount) != len(targetCount) {
			return false
		}
		for key, count := range idxCount {
			if otherCount, exists := targetCount[key]; !exists || count != otherCount {
				return false
			}
		}
	}
	return true
}

func (mw MatchWeight) MarshalJSON() ([]byte, error) {
	roleIdxs := make(map[string][]int)
	for role, idxs := range mw.RoleIdxs {
		roleIdxs[role.String()] = idxs
	}
	return json.Marshal(&struct {
		ID       string           `json:"id"`
		State    MatchState       `json:"state"`
		RoleIdxs map[string][]int `json:"role_idxs"`
		Weight   float64          `json:"weight"`
	}{
		ID:       mw.ID,
		State:    mw.State,
		RoleIdxs: roleIdxs,
		Weight:   mw.Weight,
	})
}
