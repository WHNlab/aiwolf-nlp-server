package service

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type RealtimeBroadcaster struct {
	config model.RealtimeBroadcasterConfig
	data   sync.Map
	listMu sync.Mutex
}

type RealtimeBroadcasterLog struct {
	id        string
	file      *logFile
	logs      []string
	packetIdx int
	logsMu    sync.Mutex
	updatedAt time.Time
	// 追記に失敗すると行が欠けるため、次回は全体を書き直す。
	needsRewrite bool
}

func NewRealtimeBroadcaster(config model.Config) *RealtimeBroadcaster {
	rb := &RealtimeBroadcaster{
		config: config.RealtimeBroadcaster,
	}
	if err := os.MkdirAll(rb.config.OutputDir, 0755); err != nil {
		slog.Error("出力ディレクトリの作成に失敗しました", "error", err)
		return nil
	}
	if err := os.WriteFile(filepath.Join(rb.config.OutputDir, "games.json"), []byte("[]"), 0644); err != nil {
		slog.Error("ゲーム一覧ファイルの初期化に失敗しました", "error", err)
		return nil
	}
	slog.Info("リアルタイムブロードキャスターを初期化しました", "output_dir", rb.config.OutputDir)
	return rb
}

func (rb *RealtimeBroadcaster) TrackStartGame(id string, agents []model.AgentView) {
	teamNames := make([]string, 0, len(agents))
	for _, agent := range agents {
		teamNames = append(teamNames, agent.TeamName)
	}

	name := buildLogName(rb.config.Filename, id, teamNames, time.Now())
	gameLog := &RealtimeBroadcasterLog{
		id:        id,
		file:      newLogFile(rb.config.OutputDir, name, ".jsonl", id),
		logs:      make([]string, 0),
		updatedAt: time.Now(),
	}
	// 一覧に載る名前と実ファイル名が一致するよう、公開前に確保する。
	if err := gameLog.file.claim(); err != nil {
		slog.Error("ゲームファイルの作成に失敗しました", "game_id", id, "path", gameLog.file.path(), "error", err)
	}

	rb.data.Store(id, gameLog)
}

func (rb *RealtimeBroadcaster) TrackEndGame(id string) error {
	gameLogInterface, exists := rb.data.Load(id)
	if !exists {
		return nil
	}
	gameLog := gameLogInterface.(*RealtimeBroadcasterLog)
	gameLog.logsMu.Lock()
	err := gameLog.file.saveFinal([]byte(strings.Join(gameLog.logs, "\n")))
	gameLog.logsMu.Unlock()

	rb.writeGamesListFile()
	rb.data.Delete(id)
	return err
}

// Emit はゲーム状態スナップショットとイベント固有の情報からパケットを組み立てて配信する。
// パケットのidxはゲーム単位で連番。
func (rb *RealtimeBroadcaster) Emit(id string, state model.GameState, event string, message *string, fromIdx *int, toIdx *int, bubbleIdx *int) {
	gameLogInterface, exists := rb.data.Load(id)
	if !exists {
		return
	}
	gameLog := gameLogInterface.(*RealtimeBroadcasterLog)

	gameLog.logsMu.Lock()
	gameLog.packetIdx++
	packet := model.BroadcastPacket{
		Id:        id,
		Idx:       gameLog.packetIdx,
		Day:       state.Day,
		IsDay:     state.IsDaytime,
		Agents:    state.Agents,
		Event:     event,
		Message:   message,
		FromIdx:   fromIdx,
		ToIdx:     toIdx,
		BubbleIdx: bubbleIdx,
		Timestamp: time.Now().Unix(),
	}
	data, err := json.Marshal(packet)
	if err != nil {
		gameLog.logsMu.Unlock()
		slog.Error("パケットのJSON化に失敗しました", "error", err)
		return
	}
	// 毎パケットでの全書き換え（パケット数に対しO(n^2)）を避け、新規行のみ追記する。
	// 結果のファイルは従来と同一（"\n"区切り）。1ゲームの書き込みは所有goroutineで直列。
	firstLine := len(gameLog.logs) == 0
	gameLog.logs = append(gameLog.logs, string(data))
	gameLog.updatedAt = time.Now()
	if gameLog.needsRewrite {
		gameLog.needsRewrite = gameLog.file.save([]byte(strings.Join(gameLog.logs, "\n"))) != nil
	} else if err := appendGameFileLine(gameLog.file, string(data), firstLine); err != nil {
		slog.Error("ゲームファイルへの追記に失敗しました", "game_id", id, "path", gameLog.file.path(), "error", err)
		gameLog.needsRewrite = true
	}
	gameLog.logsMu.Unlock()

	rb.writeGamesListFile()
	slog.Info("JSONLファイルにブロードキャストを保存しました", "game_id", id)
}

func appendGameFileLine(f *logFile, line string, firstLine bool) (err error) {
	if err := f.claim(); err != nil {
		return err
	}
	if !firstLine {
		line = "\n" + line
	}
	file, err := os.OpenFile(f.path(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(line)
	return errors.Join(writeErr, file.Close())
}

func (rb *RealtimeBroadcaster) writeGamesListFile() {
	type Item struct {
		ID        string    `json:"id"`
		Filename  string    `json:"filename"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	// 複数ゲームから同時に呼ばれても古い一覧で上書きしないよう排他する。
	rb.listMu.Lock()
	defer rb.listMu.Unlock()
	items := make([]Item, 0)
	rb.data.Range(func(_, value any) bool {
		gameLog := value.(*RealtimeBroadcasterLog)
		// updatedAtは所有ゲームのgoroutineがlogsMu下で更新するため、別ゲームからの
		// 一覧更新でも安全に読めるようロックする。
		gameLog.logsMu.Lock()
		item := Item{
			ID:        gameLog.id,
			Filename:  filepath.ToSlash(gameLog.file.name),
			UpdatedAt: gameLog.updatedAt,
		}
		gameLog.logsMu.Unlock()
		items = append(items, item)
		return true
	})

	data, err := json.Marshal(items)
	if err != nil {
		slog.Error("ゲーム一覧のJSON生成に失敗しました", "error", err)
		return
	}
	filePath := filepath.Join(rb.config.OutputDir, "games.json")
	if err := writeFileAtomic(filePath, data); err != nil {
		slog.Error("ゲーム一覧ファイルの作成に失敗しました", "error", err)
		return
	}
	slog.Info("ゲーム一覧ファイルを更新しました", "path", filePath)
}
