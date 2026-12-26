package matchmaking

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
	"github.com/oklog/ulid/v2"
)

type MatchOptimizer struct {
	mu               sync.RWMutex              `json:"-"`
	store            store.MatchOptimizerStore `json:"-"`
	InfiniteLoop     bool                      `json:"infinite_loop"`
	TeamCount        int                       `json:"team_count"`
	GameCount        int                       `json:"game_count"`
	RoleNumMap       map[model.Role]int        `json:"role_num_map"`
	IdxTeamMap       map[int]string            `json:"idx_team_map"`
	ScheduledMatches []model.MatchWeight       `json:"scheduled_matches"`
	EndedMatches     []map[model.Role][]int    `json:"ended_matches"`
}

func (mo *MatchOptimizer) MarshalJSON() ([]byte, error) {
	roleNumMap := make(map[string]int)
	for k, v := range mo.RoleNumMap {
		roleNumMap[k.String()] = v
	}
	endedMatches := make([]map[string][]int, len(mo.EndedMatches))
	for i, match := range mo.EndedMatches {
		endedMatches[i] = make(map[string][]int)
		for role, idxs := range match {
			endedMatches[i][role.String()] = idxs
		}
	}
	scheduledMatches := make([]model.MatchWeight, len(mo.ScheduledMatches))
	copy(scheduledMatches, mo.ScheduledMatches)
	type Alias MatchOptimizer
	return json.Marshal(&struct {
		*Alias
		RoleNumMap       map[string]int      `json:"role_num_map"`
		EndedMatches     []map[string][]int  `json:"ended_matches"`
		ScheduledMatches []model.MatchWeight `json:"scheduled_matches"`
	}{
		Alias:            (*Alias)(mo),
		RoleNumMap:       roleNumMap,
		EndedMatches:     endedMatches,
		ScheduledMatches: scheduledMatches,
	})
}

func (mo *MatchOptimizer) UnmarshalJSON(data []byte) error {
	type Alias MatchOptimizer
	aux := &struct {
		*Alias
		RoleNumMap       map[string]int     `json:"role_num_map"`
		EndedMatches     []map[string][]int `json:"ended_matches"`
		ScheduledMatches []struct {
			ID       string           `json:"id"`
			State    model.MatchState `json:"state"`
			RoleIdxs map[string][]int `json:"role_idxs"`
			Weight   float64          `json:"weight"`
		} `json:"scheduled_matches"`
	}{
		Alias: (*Alias)(mo),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	mo.RoleNumMap = make(map[model.Role]int)
	for role, num := range aux.RoleNumMap {
		mo.RoleNumMap[model.RoleFromString(role)] = num
	}
	mo.EndedMatches = make([]map[model.Role][]int, len(aux.EndedMatches))
	for i, match := range aux.EndedMatches {
		mo.EndedMatches[i] = make(map[model.Role][]int)
		for role, idxs := range match {
			mo.EndedMatches[i][model.RoleFromString(role)] = idxs
		}
	}
	mo.ScheduledMatches = make([]model.MatchWeight, len(aux.ScheduledMatches))
	for i, scheduledMatch := range aux.ScheduledMatches {
		mo.ScheduledMatches[i] = model.MatchWeight{
			ID:       scheduledMatch.ID,
			State:    scheduledMatch.State,
			RoleIdxs: make(map[model.Role][]int),
			Weight:   scheduledMatch.Weight,
		}
		// id/stateを持たない古い保存形式は予約待ちとして補完する
		if mo.ScheduledMatches[i].ID == "" {
			mo.ScheduledMatches[i].ID = ulid.Make().String()
		}
		if mo.ScheduledMatches[i].State == "" {
			mo.ScheduledMatches[i].State = model.MatchStateScheduled
		}
		for role, idxs := range scheduledMatch.RoleIdxs {
			mo.ScheduledMatches[i].RoleIdxs[model.RoleFromString(role)] = idxs
		}
	}
	return nil
}

func NewMatchOptimizer(config model.Config) (*MatchOptimizer, error) {
	if err := validateMatchingConfig(config); err != nil {
		slog.Error("マッチング設定の検証に失敗しました", "error", err)
		return nil, err
	}
	st := store.NewFileMatchOptimizerStore(config.Matching.OutputPath)
	data, err := st.Load()
	if err != nil {
		// 履歴なしのときだけ新規作成する。それ以外の読み込み失敗は
		// 既存履歴の上書き喪失を防ぐため起動エラーにする。
		if errors.Is(err, os.ErrNotExist) {
			return NewMatchOptimizerFromConfig(config)
		}
		slog.Error("マッチオプティマイザの読み込みに失敗しました", "error", err)
		return nil, err
	}
	var mo MatchOptimizer
	if err := json.Unmarshal(data, &mo); err != nil {
		slog.Error("マッチオプティマイザのパースに失敗しました", "error", err)
		return nil, err
	}
	// 中断前に取り出したままのマッチは予約待ちに戻す。進行中のまま残ると二度と消化されない。
	for i := range mo.ScheduledMatches {
		if mo.ScheduledMatches[i].State == model.MatchStateInProgress {
			mo.ScheduledMatches[i].State = model.MatchStateScheduled
		}
	}
	mo.store = st
	if err := mo.validateConfig(config); err != nil {
		// 呼び出し元は原因を含まないエラーに置き換えるため、差分はここで出力する
		slog.Error("マッチオプティマイザの検証に失敗しました", "error", err)
		return nil, err
	}
	// 対戦が1件もない履歴は、無限ループでない限り読み込んでも永遠にマッチしないため拒否する。
	// 縮約で予定が減った履歴も正当なので、件数がgame_countと一致するかは見ない。
	if len(mo.ScheduledMatches)+len(mo.EndedMatches) == 0 && !mo.InfiniteLoop {
		err := errors.New("保存済みの対戦表に対戦がありません。matching.output_path を変更するか、既存の履歴ファイルを移動してください")
		slog.Error("マッチオプティマイザの検証に失敗しました", "error", err)
		return nil, err
	}
	if err := mo.save(); err != nil {
		slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
	}
	return &mo, nil
}

// validateConfig は保存済み対戦表を現在の設定と照合する。
// 不一致の場合は全項目の差分を示してエラーにし、履歴の暗黙の上書きを防ぐ。
func (mo *MatchOptimizer) validateConfig(config model.Config) error {
	roles, err := model.RolesFromConfig(config)
	if err != nil {
		return err
	}
	var diffs []string
	if mo.TeamCount != config.Matching.TeamCount {
		diffs = append(diffs, fmt.Sprintf("team_count: 履歴=%d 設定=%d", mo.TeamCount, config.Matching.TeamCount))
	}
	if mo.GameCount != config.Matching.GameCount {
		diffs = append(diffs, fmt.Sprintf("game_count: 履歴=%d 設定=%d", mo.GameCount, config.Matching.GameCount))
	}
	if mo.InfiniteLoop != config.Matching.InfiniteLoop {
		diffs = append(diffs, fmt.Sprintf("infinite_loop: 履歴=%t 設定=%t", mo.InfiniteLoop, config.Matching.InfiniteLoop))
	}
	// 0人の役職と欠落は同一視する
	roleSet := make(map[model.Role]bool)
	for role := range mo.RoleNumMap {
		roleSet[role] = true
	}
	for role := range roles {
		roleSet[role] = true
	}
	for role := range roleSet {
		if mo.RoleNumMap[role] != roles[role] {
			diffs = append(diffs, fmt.Sprintf("role_num_map[%s]: 履歴=%d 設定=%d", role.String(), mo.RoleNumMap[role], roles[role]))
		}
	}
	if len(diffs) > 0 {
		sort.Strings(diffs)
		return fmt.Errorf("保存済みの対戦表と設定が一致しません（%s）。matching.output_path を変更するか、既存の履歴ファイルを移動してください", strings.Join(diffs, ", "))
	}
	return nil
}

// validateMatchingConfig は対戦表を生成できる設定かを検証する。
// game_count が0以下だと空の対戦表しか作れず、team_count が役職数の
// 合計を下回ると全役職を割り当てられないため、生成前に拒否する。
func validateMatchingConfig(config model.Config) error {
	roles, err := model.RolesFromConfig(config)
	if err != nil {
		return err
	}
	if config.Matching.GameCount <= 0 {
		return fmt.Errorf("matching.game_count は1以上である必要があります: %d", config.Matching.GameCount)
	}
	roleSum := 0
	for _, n := range roles {
		roleSum += n
	}
	if config.Matching.TeamCount < roleSum {
		return fmt.Errorf("matching.team_count が役職数の合計を下回っています: team_count=%d 役職数=%d", config.Matching.TeamCount, roleSum)
	}
	return nil
}

func NewMatchOptimizerFromConfig(config model.Config) (*MatchOptimizer, error) {
	slog.Info("マッチオプティマイザを作成します")
	if err := validateMatchingConfig(config); err != nil {
		return nil, err
	}
	roles, err := model.RolesFromConfig(config)
	if err != nil {
		return nil, err
	}
	mo := &MatchOptimizer{
		store:        store.NewFileMatchOptimizerStore(config.Matching.OutputPath),
		InfiniteLoop: config.Matching.InfiniteLoop,
		TeamCount:    config.Matching.TeamCount,
		GameCount:    config.Matching.GameCount,
		RoleNumMap:   roles,
		IdxTeamMap:   map[int]string{},
	}
	if err := mo.initialize(); err != nil {
		return nil, err
	}
	return mo, nil
}

// ReserveMatch は候補マッチの選択・待機部屋からの接続の取得・進行中へのマークを
// 一つの操作として行う。同じ対戦を複数のゲームへ取り出さないため、
// 取り出しから進行中化までオプティマイザのロックで直列化する。
// ロックの取得順は常にオプティマイザ→待機部屋（待機部屋はオプティマイザを呼ばない）。
func (mo *MatchOptimizer) ReserveMatch(wr *WaitingRoom) (string, map[model.Role][]model.Connection, error) {
	mo.mu.Lock()
	defer mo.mu.Unlock()

	// 重み0のマッチも再試行はするが最後に回すため、候補を見る前に並べ替える
	sort.SliceStable(mo.ScheduledMatches, func(i, j int) bool {
		return mo.ScheduledMatches[i].Weight > mo.ScheduledMatches[j].Weight
	})

	if !mo.hasPositiveScheduledMatch() && mo.InfiniteLoop {
		slog.Info("重みのあるスケジュール済みマッチがないため、新たに追加します")
		if err := mo.appendLocked(); err != nil {
			slog.Error("スケジュール済みマッチの追加に失敗しました", "error", err)
		}
	}

	for i := range mo.ScheduledMatches {
		match := &mo.ScheduledMatches[i]
		if match.State != model.MatchStateScheduled {
			continue
		}
		teamMatch, ok := mo.registeredTeamMatch(match.RoleIdxs)
		if !ok {
			continue
		}
		roleMapConns, ok := wr.TakeConnectionsIfReady(teamMatch)
		if !ok {
			continue
		}
		match.State = model.MatchStateInProgress
		if err := mo.save(); err != nil {
			slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
		}
		slog.Info("マッチを進行中にしました", "match_id", match.ID)
		return match.ID, roleMapConns, nil
	}
	return "", nil, errors.New("実行可能なスケジュール済みマッチがありません")
}

func (mo *MatchOptimizer) hasPositiveScheduledMatch() bool {
	for _, match := range mo.ScheduledMatches {
		if match.State == model.MatchStateScheduled && match.Weight > 0.0 {
			return true
		}
	}
	return false
}

// registeredTeamMatch は役職idxのマッチをチーム名のマッチへ変換する。
// 未登録・空のチームidxを含むマッチは空チーム名の接続と誤って一致するため除外する。
func (mo *MatchOptimizer) registeredTeamMatch(roleIdxs map[model.Role][]int) (map[model.Role][]string, bool) {
	for _, idxs := range roleIdxs {
		for _, idx := range idxs {
			team, exists := mo.IdxTeamMap[idx]
			if !exists || team == "" {
				return nil, false
			}
		}
	}
	return util.IdxMatchToTeamNameMatch(mo.IdxTeamMap, roleIdxs), true
}

func (mo *MatchOptimizer) UpdateTeam(team string) {
	if team == "" {
		slog.Warn("空のチーム名は登録できません")
		return
	}
	mo.mu.Lock()
	defer mo.mu.Unlock()
	for _, t := range mo.IdxTeamMap {
		if t == team {
			slog.Info("チームが既に登録されています", "team", team)
			return
		}
	}
	idx := len(mo.IdxTeamMap)
	if idx >= mo.TeamCount {
		slog.Warn("チーム数が上限に達しているため追加できません", "team", team)
		return
	}
	mo.IdxTeamMap[idx] = team
	slog.Info("チームを追加しました", "team", team, "idx", idx)
	if err := mo.save(); err != nil {
		slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
	}
}

func (mo *MatchOptimizer) initialize() error {
	mo.mu.Lock()
	defer mo.mu.Unlock()
	slog.Info("マッチオプティマイザを初期化します")
	mo.EndedMatches = []map[model.Role][]int{}
	mo.ScheduledMatches = []model.MatchWeight{}
	return mo.appendLocked()
}

// appendLocked はmo.muを保持した状態で呼ぶこと。
// 呼び出し側がロック中にこれを呼べるよう、ここではロックを取らない。
func (mo *MatchOptimizer) appendLocked() error {
	theoretical, roles := util.CalcTheoretical(mo.RoleNumMap, mo.GameCount, mo.TeamCount)
	slog.Info("各役職の理論値を計算しました", "theoretical", theoretical)

	maxAttempts := mo.GameCount * mo.TeamCount * 5
	var bestMatches []map[model.Role][]int
	bestDeviation := math.MaxFloat64
	slog.Info("マッチング最適化を開始します", "attempts", maxAttempts)

	for attempt := range maxAttempts {
		matches, deviation := util.GenerateMatches(mo.GameCount, mo.TeamCount, roles, theoretical)
		// 生成件数がgame_countに満たない解は要件を満たさないため比較対象から外す
		if len(matches) != mo.GameCount {
			continue
		}
		if bestMatches == nil || deviation < bestDeviation {
			slog.Info("より良い解が見つかりました", "deviation", deviation, "attempt", attempt)
			bestMatches = matches
			bestDeviation = deviation
		}
	}

	if bestMatches != nil {
		for _, match := range bestMatches {
			mo.ScheduledMatches = append(mo.ScheduledMatches, model.NewMatchWeight(match))
		}
		if err := mo.save(); err != nil {
			slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
		}
		slog.Info("最良の解を採用します", "bestDeviation", bestDeviation)
		return nil
	}
	return errors.New("最適なマッチングが見つかりませんでした")
}

// SetMatchEndByID は指定IDの進行中マッチを終了済みとして履歴へ移す。
func (mo *MatchOptimizer) SetMatchEndByID(id string) {
	mo.mu.Lock()
	defer mo.mu.Unlock()
	for i, match := range mo.ScheduledMatches {
		if match.ID == id {
			mo.EndedMatches = append(mo.EndedMatches, match.RoleIdxs)
			mo.ScheduledMatches = append(mo.ScheduledMatches[:i], mo.ScheduledMatches[i+1:]...)
			slog.Info("スケジュールされたマッチから削除しました", "match_id", id, "length", len(mo.ScheduledMatches))
			slog.Info("マッチを終了済みにしました", "match_id", id, "length", len(mo.EndedMatches))
			if err := mo.save(); err != nil {
				slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
			}
			return
		}
	}
	slog.Warn("指定されたマッチが見つかりませんでした", "match_id", id)
}

// SetMatchFailureByID は指定IDのマッチを予約待ちへ戻す。
// 失敗した対戦も最後尾で再試行するため、重みは0にする。
func (mo *MatchOptimizer) SetMatchFailureByID(id string) {
	mo.mu.Lock()
	defer mo.mu.Unlock()
	for i, match := range mo.ScheduledMatches {
		if match.ID == id {
			mo.ScheduledMatches[i].State = model.MatchStateScheduled
			mo.ScheduledMatches[i].Weight = 0
			slog.Info("マッチを失敗として予約待ちに戻しました", "match_id", id)
			if err := mo.save(); err != nil {
				slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
			}
			return
		}
	}
	slog.Warn("指定されたマッチが見つかりませんでした", "match_id", id)
}

func (mo *MatchOptimizer) save() error {
	if mo.store == nil {
		return errors.New("マッチオプティマイザのストアが設定されていません")
	}
	jsonData, err := json.Marshal(mo)
	if err != nil {
		return err
	}
	return mo.store.Save(jsonData)
}
