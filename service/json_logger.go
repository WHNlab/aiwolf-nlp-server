package service

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type JSONLogger struct {
	config model.JSONLoggerConfig
	data   sync.Map
}

type JSONLog struct {
	file         *logFile
	agents       []any
	winSide      model.Team
	entries      []any
	timestampMap sync.Map
	requestMap   sync.Map
	mu           sync.Mutex
}

func NewJSONLogger(config model.Config) *JSONLogger {
	return &JSONLogger{
		config: config.JSONLogger,
	}
}

func (j *JSONLogger) TrackStartGame(id string, agents []model.AgentView) {
	data := &JSONLog{
		agents:  make([]any, 0),
		entries: make([]any, 0),
		winSide: model.T_NONE,
	}

	for _, agent := range agents {
		data.agents = append(data.agents,
			map[string]any{
				"idx":  agent.Idx,
				"team": agent.TeamName,
				"name": agent.OriginalName,
				"role": agent.Role,
			},
		)
	}

	teams := make([]string, 0, len(agents))
	for _, agent := range agents {
		teams = append(teams, agent.TeamName)
	}
	name := buildLogName(j.config.Filename, id, teams, time.Now())
	data.file = newLogFile(j.config.OutputDir, name, ".json", id)
	if err := data.file.claim(); err != nil {
		slog.Error("JSONログの作成に失敗しました", "game_id", id, "path", data.file.path(), "error", err)
	}
	j.data.Store(id, data)
}

func (j *JSONLogger) TrackEndGame(id string, winSide model.Team) error {
	dataInterface, exists := j.data.LoadAndDelete(id)
	if !exists {
		return nil
	}
	data := dataInterface.(*JSONLog)
	data.mu.Lock()
	defer data.mu.Unlock()
	data.winSide = winSide
	jsonData, err := data.marshal(id)
	if err != nil {
		slog.Error("JSONログの変換に失敗しました", "game_id", id, "path", data.file.path(), "error", err)
		return err
	}
	return data.file.saveFinal(jsonData)
}

func (j *JSONLogger) TrackStartRequest(id string, agent model.AgentView, request json.RawMessage) {
	if dataInterface, exists := j.data.Load(id); exists {
		data := dataInterface.(*JSONLog)
		data.timestampMap.Store(agent.OriginalName, time.Now().Unix())
		data.requestMap.Store(agent.OriginalName, request)
	}
}

func (j *JSONLogger) TrackEndRequest(id string, agent model.AgentView, response string, err error) {
	if dataInterface, exists := j.data.Load(id); exists {
		data := dataInterface.(*JSONLog)
		timestamp := time.Now().Unix()

		entry := map[string]any{
			"agent":              agent.String(),
			"response_timestamp": timestamp,
		}

		if requestTimestampInterface, exists := data.timestampMap.LoadAndDelete(agent.OriginalName); exists {
			entry["request_timestamp"] = requestTimestampInterface.(int64)
		}

		if requestInterface, exists := data.requestMap.LoadAndDelete(agent.OriginalName); exists {
			if raw, ok := requestInterface.(json.RawMessage); ok && len(raw) > 0 {
				entry["request"] = string(raw)
			}
		}

		if response != "" {
			entry["response"] = response
		}

		if err != nil {
			entry["error"] = err.Error()
		}

		data.mu.Lock()
		data.entries = append(data.entries, entry)
		data.mu.Unlock()

		j.saveGameData(id)
	}
}

func (j *JSONLogger) TrackTalk(id string, agent model.AgentView, request model.Request, talk model.TalkView) {
	if dataInterface, exists := j.data.Load(id); exists {
		data := dataInterface.(*JSONLog)

		entry := map[string]any{
			"agent":              agent.String(),
			"response":           talk.Text,
			"request_timestamp":  talk.Time.Unix(),
			"response_timestamp": talk.Time.Unix(),
		}

		if jsonData, marshalErr := json.Marshal(request); marshalErr == nil {
			entry["request"] = string(jsonData)
		}

		data.mu.Lock()
		data.entries = append(data.entries, entry)
		data.mu.Unlock()

		j.saveGameData(id)
	}
}

func (j *JSONLogger) TrackPhase(id string, request model.Request) {
	if dataInterface, exists := j.data.Load(id); exists {
		data := dataInterface.(*JSONLog)

		now := time.Now().Unix()

		entry := map[string]any{
			"agent":              "",
			"request_timestamp":  now,
			"response_timestamp": now,
		}

		if jsonData, marshalErr := json.Marshal(request); marshalErr == nil {
			entry["request"] = string(jsonData)
		}

		data.mu.Lock()
		data.entries = append(data.entries, entry)
		data.mu.Unlock()

		j.saveGameData(id)
	}
}

func (j *JSONLogger) saveGameData(id string) error {
	dataInterface, exists := j.data.Load(id)
	if !exists {
		return nil
	}
	data := dataInterface.(*JSONLog)
	// リクエストは並行して完了するため、古い内容が後から書かれないよう保存まで排他する。
	data.mu.Lock()
	defer data.mu.Unlock()
	jsonData, err := data.marshal(id)
	if err != nil {
		slog.Error("JSONログの変換に失敗しました", "game_id", id, "path", data.file.path(), "error", err)
		return err
	}
	return data.file.save(jsonData)
}

// marshal は mu を保持して呼ぶ。
func (data *JSONLog) marshal(id string) ([]byte, error) {
	jsonData, err := json.Marshal(map[string]any{
		"game_id":  id,
		"win_side": data.winSide,
		"agents":   data.agents,
		"entries":  data.entries,
	})
	if err != nil {
		return nil, fmt.Errorf("JSONの生成に失敗しました: %w", err)
	}
	return jsonData, nil
}
