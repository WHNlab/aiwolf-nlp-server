package matchmaking

import (
	"bufio"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
)

func Analyzer(config model.Config) {
	data, err := os.ReadFile(config.Matching.OutputPath)
	if err != nil {
		slog.Warn("マッチオプティマイザの読み込みに失敗しました", "error", err)
		return
	}
	var mo MatchOptimizer
	if err := json.Unmarshal(data, &mo); err != nil {
		slog.Error("マッチオプティマイザのパースに失敗しました", "error", err)
		return
	}

	slog.Info("マッチオプティマイザの統計データを分析します")
	for idx, team := range mo.IdxTeamMap {
		slog.Info("登録済みチームを取得しました", "idx", idx, "team", team)

		scheduledRoles := make(map[model.Role]int)
		for _, match := range mo.ScheduledMatches {
			for role, idxs := range match.RoleIdxs {
				for _, i := range idxs {
					if idx == i {
						scheduledRoles[role]++
					}
				}
			}
		}
		sum := 0
		for _, count := range scheduledRoles {
			sum += count
		}
		slog.Info("スケジュールされた役職を取得しました", "idx", idx, "roles", scheduledRoles, "sum", sum)

		endedRoles := make(map[model.Role]int)
		for _, match := range mo.EndedMatches {
			for role, idxs := range match {
				for _, i := range idxs {
					if idx == i {
						endedRoles[role]++
					}
				}
			}
		}
		sum = 0
		for _, count := range endedRoles {
			sum += count
		}
		slog.Info("終了した役職を取得しました", "idx", idx, "roles", endedRoles, "sum", sum)
	}

	if config.GameLogger.Enable {
		slog.Info("ログサービスの統計データを分析します")

		filePaths, err := filepath.Glob(filepath.Join(config.GameLogger.OutputDir, "*.log"))
		if err != nil {
			slog.Warn("ファイルの取得に失敗しました", "error", err)
		}

		counts := make(map[string]map[model.Role]*Count)
		unreadable := 0

		for _, filePath := range filePaths {
			stats, ok := analyzeGameLogFile(filePath)
			if !ok {
				unreadable++
				continue
			}

			if len(stats.teamsRole) == 0 {
				slog.Warn("役職が取得できませんでした", "file", filePath)
				unreadable++
				continue
			}

			if stats.winSide == nil {
				slog.Warn("結果が取得できませんでした", "file", filePath)
				unreadable++
				continue
			}

			for team, role := range stats.teamsRole {
				if _, exists := counts[team]; !exists {
					counts[team] = make(map[model.Role]*Count)
				}
				if _, exists := counts[team][role]; !exists {
					counts[team][role] = &Count{}
				}

				if slices.Contains(stats.errorTeams, team) {
					counts[team][role].Error++
				}

				if *stats.winSide == model.T_NONE {
					counts[team][role].None++
				} else {
					counts[team][role].Succeed++

					if *stats.winSide == model.T_VILLAGER && role != model.R_WEREWOLF && role != model.R_POSSESSED {
						counts[team][role].Win++
					} else if *stats.winSide == model.T_WEREWOLF && (role == model.R_WEREWOLF || role == model.R_POSSESSED) {
						counts[team][role].Win++
					} else {
						counts[team][role].Lose++
					}
				}
			}
		}
		if unreadable > 0 {
			slog.Info("集計できなかったログファイルがあります", "count", unreadable)
		}

		for team, roles := range counts {
			global := &Count{}
			for role, count := range roles {
				slog.Info("統計データを取得しました", "team", team, "role", role, "win", count.Win, "lose", count.Lose, "error", count.Error, "none", count.None, "succeed", count.Succeed)
				global.Win += count.Win
				global.Lose += count.Lose
				global.Error += count.Error
				global.None += count.None
				global.Succeed += count.Succeed
			}
			slog.Info("統計データを取得しました", "team", team, "win", global.Win, "lose", global.Lose, "error", global.Error, "none", global.None, "succeed", global.Succeed)
		}
	}
}

// gameLogStats はゲームログ1ファイル分の解析結果。
type gameLogStats struct {
	teamsRole  map[string]model.Role
	errorTeams []string
	winSide    *model.Team
}

// analyzeGameLogFile は1ファイル分のゲームログを解析する。
// Open失敗や走査エラーのファイルは呼び出し元で集計しないよう ok=false を返す。
func analyzeGameLogFile(filePath string) (gameLogStats, bool) {
	stats := gameLogStats{teamsRole: make(map[string]model.Role)}
	file, err := os.Open(filePath)
	if err != nil {
		slog.Warn("ファイルの読み込みに失敗しました", "file", filePath, "error", err)
		return stats, false
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	// 発言を含む行が既定の64KB上限を超えることがあるため、バッファを広げる
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		values := strings.Split(line, ",")
		if (len(values) == 6 || len(values) == 7) && values[1] == "status" {
			if values[0] == "0" {
				team := strings.TrimRight(values[5], "1234567890")
				role := model.RoleFromString(values[3])
				stats.teamsRole[team] = role
			} else {
				team := strings.TrimRight(values[5], "1234567890")
				status := values[4]
				if status == "" {
					stats.errorTeams = append(stats.errorTeams, team)
				}
			}
		}
		if len(values) == 5 && values[1] == "result" {
			side := model.TeamFromString(values[4])
			stats.winSide = &side
		}
	}
	if err := scanner.Err(); err != nil {
		slog.Warn("ファイルの走査に失敗しました", "file", filePath, "error", err)
		return stats, false
	}
	return stats, true
}

func Reduction(src model.Config, dst model.Config) {
	Analyzer(dst)

	srcData, err := os.ReadFile(src.Matching.OutputPath)
	if err != nil {
		slog.Warn("マッチオプティマイザの読み込みに失敗しました", "error", err)
		return
	}
	var srcMo MatchOptimizer
	if err := json.Unmarshal(srcData, &srcMo); err != nil {
		slog.Error("マッチオプティマイザのパースに失敗しました", "error", err)
		return
	}

	dstData, err := os.ReadFile(dst.Matching.OutputPath)
	if err != nil {
		slog.Warn("マッチオプティマイザの読み込みに失敗しました", "error", err)
		return
	}
	var dstMo MatchOptimizer
	if err := json.Unmarshal(dstData, &dstMo); err != nil {
		slog.Error("マッチオプティマイザのパースに失敗しました", "error", err)
		return
	}
	dstMo.store = store.NewFileMatchOptimizerStore(dst.Matching.OutputPath)

	// インデックスは接続順で決まるため、チーム名集合が一致しないと対応が取れない
	dstIdxByTeam := make(map[string]int, len(dstMo.IdxTeamMap))
	for idx, team := range dstMo.IdxTeamMap {
		dstIdxByTeam[team] = idx
	}
	if len(dstIdxByTeam) != len(srcMo.IdxTeamMap) {
		slog.Error("縮約元と縮約先のチーム名が一致しないため、縮約を中止します", "src", srcMo.IdxTeamMap, "dst", dstMo.IdxTeamMap)
		return
	}
	for _, team := range srcMo.IdxTeamMap {
		if _, exists := dstIdxByTeam[team]; !exists {
			slog.Error("縮約元と縮約先のチーム名が一致しないため、縮約を中止します", "src", srcMo.IdxTeamMap, "dst", dstMo.IdxTeamMap)
			return
		}
	}

	for _, srcMatch := range srcMo.EndedMatches {
		// 縮約元のインデックスをチーム名経由で縮約先のインデックスへ変換する
		converted := make(map[model.Role][]int, len(srcMatch))
		for role, idxs := range srcMatch {
			dstIdxs := make([]int, len(idxs))
			for i, idx := range idxs {
				// 未登録のインデックスが 0 番のチームに化けないよう、どの予定とも一致しない -1 にする
				dstIdxs[i] = -1
				if team, exists := srcMo.IdxTeamMap[idx]; exists {
					dstIdxs[i] = dstIdxByTeam[team]
				}
			}
			converted[role] = dstIdxs
		}
		for i, dstMatch := range dstMo.ScheduledMatches {
			if dstMatch.Equal(model.MatchWeight{RoleIdxs: converted}) {
				dstMo.ScheduledMatches = append(dstMo.ScheduledMatches[:i], dstMo.ScheduledMatches[i+1:]...)
				slog.Info("重複したマッチを削除しました", "match", converted)
				// 終了1件につき予定を1件だけ削除する
				break
			}
		}
	}

	if err := dstMo.save(); err != nil {
		slog.Error("マッチオプティマイザの保存に失敗しました", "error", err)
	}
	Analyzer(dst)
}

type Count struct {
	Succeed int
	None    int
	Win     int
	Lose    int
	Error   int
}
