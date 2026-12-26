package orchestrator

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/logic"
	"github.com/aiwolfdial/aiwolf-nlp-server/matchmaking"
	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer"
	"github.com/gorilla/websocket"
)

// 待機部屋・マッチオプティマイザ・進行中ゲームの登録簿を持ち、マッチングとゲームの
// 生成・破棄を担う。終了したゲームは登録簿から取り除かれるため、登録簿は実行中の
// ゲームのみを表す。
type GameManager struct {
	config          model.Config
	gameSetting     *model.Setting
	waitingRoom     *matchmaking.WaitingRoom
	matchOptimizer  *matchmaking.MatchOptimizer
	observerFactory func() observer.GameObserver
	games           sync.Map
	shuttingDown    atomic.Bool
	// drainMu は running.Add を停止開始より前に限定する。
	drainMu sync.RWMutex
	running sync.WaitGroup
}

type gameEntry struct {
	game      *logic.Game
	agents    []model.AgentView
	startedAt time.Time
}

func (e *gameEntry) snapshot() model.GameSnapshot {
	agents := make([]model.AgentView, len(e.agents))
	copy(agents, e.agents)
	return model.GameSnapshot{
		ID:       e.game.GetID(),
		Finished: e.game.IsFinished(),
		Agents:   agents,
	}
}

func NewGameManager(config model.Config, gameSetting *model.Setting, waitingRoom *matchmaking.WaitingRoom, matchOptimizer *matchmaking.MatchOptimizer, observerFactory func() observer.GameObserver) *GameManager {
	return &GameManager{
		config:          config,
		gameSetting:     gameSetting,
		waitingRoom:     waitingRoom,
		matchOptimizer:  matchOptimizer,
		observerFactory: observerFactory,
	}
}

// 接続を待機部屋へ追加し、マッチが成立すればゲームを生成して開始する。
func (m *GameManager) TryStartGame(conn model.Connection) {
	m.drainMu.RLock()
	defer m.drainMu.RUnlock()
	// NAME応答を待つ間に停止が始まった接続で、新しいゲームを作らない。
	if m.shuttingDown.Load() {
		slog.Warn("停止準備中のため接続を切断します", "team_name", conn.TeamName)
		// サーバ都合の切断だと分かるようにする。
		conn.Conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseServiceRestart, "サーバは停止準備中です"), time.Now().Add(time.Second))
		conn.Conn.Close()
		return
	}
	m.waitingRoom.AddConnection(conn.TeamName, conn)

	var game *logic.Game
	var matchID string
	if m.matchOptimizer != nil {
		for _, team := range m.waitingRoom.Teams() {
			m.matchOptimizer.UpdateTeam(team)
		}
		// 候補の選択・接続の取り出し・進行中化を1操作で行い、対戦の二重取り出しを防ぐ
		id, roleMapConns, err := m.matchOptimizer.ReserveMatch(m.waitingRoom)
		if err != nil {
			slog.Error("待機部屋からの接続の取得に失敗しました", "error", err)
			return
		}
		matchID = id
		game = logic.NewGameWithRole(&m.config, m.gameSetting, roleMapConns)
	} else {
		connections, err := m.waitingRoom.GetConnections()
		if err != nil {
			slog.Error("待機部屋からの接続の取得に失敗しました", "error", err)
			return
		}
		game = logic.NewGame(&m.config, m.gameSetting, connections)
	}

	game.SetObserver(m.observerFactory())
	m.games.Store(game.GetID(), &gameEntry{
		game:      game,
		agents:    game.AgentViews(),
		startedAt: time.Now(),
	})

	m.running.Add(1)
	go func() {
		defer m.running.Done()
		winSide := game.Start()
		if m.matchOptimizer != nil {
			// 役職構成が同じ別マッチと区別するため、予約したIDで結果を報告する
			if winSide != model.T_NONE {
				m.matchOptimizer.SetMatchEndByID(matchID)
			} else {
				m.matchOptimizer.SetMatchFailureByID(matchID)
			}
		}
		// 終了したゲームを登録簿から取り除く。これがないとプロセス終了まで残り続ける。
		m.games.Delete(game.GetID())
	}()
}

func (m *GameManager) ActiveCount() int {
	count := 0
	m.games.Range(func(_, _ any) bool {
		count++
		return true
	})
	return count
}

func (m *GameManager) ListGames() []model.GameSnapshot {
	snapshots := make([]model.GameSnapshot, 0)
	m.games.Range(func(_, value any) bool {
		snapshots = append(snapshots, value.(*gameEntry).snapshot())
		return true
	})
	return snapshots
}

func (m *GameManager) GetGame(id string) (model.GameSnapshot, bool) {
	value, ok := m.games.Load(id)
	if !ok {
		return model.GameSnapshot{}, false
	}
	return value.(*gameEntry).snapshot(), true
}

func (m *GameManager) BeginShutdown() {
	m.drainMu.Lock()
	defer m.drainMu.Unlock()
	m.shuttingDown.Store(true)
}

func (m *GameManager) IsShuttingDown() bool {
	return m.shuttingDown.Load()
}

// WaitAllFinished は開始済みゲームの後処理まで待つ。BeginShutdown の後に呼ぶ。
func (m *GameManager) WaitAllFinished() {
	m.running.Wait()
	slog.Info("全てのゲームが終了しました")
}
