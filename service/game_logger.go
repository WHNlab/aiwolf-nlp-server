package service

import (
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type GameLogger struct {
	config model.GameLoggerConfig
	data   sync.Map
}

type GameLog struct {
	file *logFile
	logs []string
	mu   sync.Mutex
}

func NewGameLogger(config model.Config) *GameLogger {
	return &GameLogger{
		config: config.GameLogger,
	}
}

func (g *GameLogger) TrackStartGame(id string, agents []model.AgentView) {
	teams := make([]string, 0, len(agents))
	for _, agent := range agents {
		teams = append(teams, agent.TeamName)
	}
	name := buildLogName(g.config.Filename, id, teams, time.Now())
	data := &GameLog{
		file: newLogFile(g.config.OutputDir, name, ".log", id),
		logs: make([]string, 0),
	}
	if err := data.file.claim(); err != nil {
		slog.Error("ゲームログの作成に失敗しました", "game_id", id, "path", data.file.path(), "error", err)
	}
	g.data.Store(id, data)
}

func (g *GameLogger) TrackEndGame(id string) error {
	dataInterface, exists := g.data.LoadAndDelete(id)
	if !exists {
		return nil
	}
	data := dataInterface.(*GameLog)
	data.mu.Lock()
	defer data.mu.Unlock()
	return data.file.saveFinal([]byte(strings.Join(data.logs, "\n")))
}

func (g *GameLogger) AppendLog(id string, log string) error {
	dataInterface, exists := g.data.Load(id)
	if !exists {
		return nil
	}
	data := dataInterface.(*GameLog)
	// 古い内容が後から書かれないよう、保存まで排他する。
	data.mu.Lock()
	defer data.mu.Unlock()
	data.logs = append(data.logs, log)
	return data.file.save([]byte(strings.Join(data.logs, "\n")))
}
