package service

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxFileNameBytes = 255
	// 拡張子（最長 ".jsonl"）と衝突回避の "_{game_id}_99" を足しても上限を超えないための予約分。
	fileExtReserve = len(".jsonl")
)

func collisionReserve(gameID string) int {
	return len("_") + len(gameID) + len("_99")
}

// buildLogName はログのファイル名（拡張子なし）を組み立てる。結果は必ず出力先ディレクトリ内を指す。
func buildLogName(template string, gameID string, teams []string, now time.Time) string {
	safeTeams := make([]string, len(teams))
	for i, team := range teams {
		safeTeams[i] = sanitizeNamePart(team)
	}
	slices.Sort(safeTeams)
	joined := strings.Join(safeTeams, "_")

	fill := func(teamNames string) string {
		return strings.NewReplacer(
			"{game_id}", sanitizeNamePart(gameID),
			"{timestamp}", strconv.FormatInt(now.Unix(), 10),
			"{teams}", teamNames,
		).Replace(template)
	}

	limit := maxFileNameBytes - fileExtReserve - collisionReserve(gameID)
	name := fill(joined)
	// 末尾の {game_id} が切れないよう、まずチーム名の側を削る。
	if count := strings.Count(template, "{teams}"); count > 0 {
		if over := len(filepath.Base(name)) - limit; over > 0 {
			name = fill(truncateBytes(joined, len(joined)-(over+count-1)/count))
		}
	}

	parts := strings.Split(filepath.ToSlash(name), "/")
	for i, part := range parts {
		parts[i] = truncateBytes(part, limit)
	}
	name = filepath.FromSlash(strings.Join(parts, "/"))

	if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
		return sanitizeNamePart(gameID)
	}
	return filepath.Clean(name)
}

// sanitizeNamePart はクライアント由来の文字列がパスの区切りや親参照として解釈されないようにする。
func sanitizeNamePart(s string) string {
	s = strings.ToValidUTF8(s, "_")
	s = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) || r == ' ' || r == ' ' {
			return '_'
		}
		return r
	}, s)
	return strings.ReplaceAll(s, "..", "_")
}

// truncateBytes は UTF-8 の文字の途中で切らずに、limit バイト以内へ縮める。
func truncateBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	limit = max(limit, 0)
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
