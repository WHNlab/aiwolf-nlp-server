package logic

import (
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"sync/atomic"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
	"github.com/oklog/ulid/v2"
)

type Game struct {
	id                string
	agents            []*model.Agent
	winSide           model.Team
	isFinished        atomic.Bool
	ruleset           model.RulesetView
	setting           model.SettingView
	currentDay        int
	publicTurnSeq     uint64
	isDaytime         bool
	gameStatuses      map[int]*model.GameStatus
	lastTalkIdxMap    map[*model.Agent]int
	lastWhisperIdxMap map[*model.Agent]int
	obs               observer.GameObserver
}

func NewGame(config *model.Config, settings *model.Setting, conns []model.Connection) *Game {
	id := ulid.Make().String()
	var agents []*model.Agent
	if config.CustomProfile.Enable {
		agents = util.CreateAgentsWithProfiles(conns, settings.RoleNumMap, config.CustomProfile.Profiles, config.CustomProfile.ProfileEncoding)
	} else {
		agents = util.CreateAgents(conns, settings.RoleNumMap)
	}
	gameStatus := model.NewInitializeGameStatus(agents)
	gameStatuses := make(map[int]*model.GameStatus)
	gameStatuses[0] = &gameStatus
	slog.Info("ゲームを作成しました", "id", id)
	return &Game{
		id:                id,
		agents:            agents,
		winSide:           model.T_NONE,
		ruleset:           model.NewRulesetView(*config),
		setting:           model.NewSettingView(settings),
		currentDay:        0,
		isDaytime:         true,
		gameStatuses:      gameStatuses,
		lastTalkIdxMap:    make(map[*model.Agent]int),
		lastWhisperIdxMap: make(map[*model.Agent]int),
		obs:               observer.NoopObserver{},
	}
}

func NewGameWithRole(config *model.Config, settings *model.Setting, roleMapConns map[model.Role][]model.Connection) *Game {
	id := ulid.Make().String()
	var agents []*model.Agent
	if config.CustomProfile.Enable {
		agents = util.CreateAgentsWithRoleAndProfile(roleMapConns, config.CustomProfile.Profiles, config.CustomProfile.ProfileEncoding)
	} else {
		agents = util.CreateAgentsWithRole(roleMapConns)
	}
	gameStatus := model.NewInitializeGameStatus(agents)
	gameStatuses := make(map[int]*model.GameStatus)
	gameStatuses[0] = &gameStatus
	slog.Info("ゲームを作成しました", "id", id)
	return &Game{
		id:                id,
		agents:            agents,
		winSide:           model.T_NONE,
		ruleset:           model.NewRulesetView(*config),
		setting:           model.NewSettingView(settings),
		currentDay:        0,
		isDaytime:         true,
		gameStatuses:      gameStatuses,
		lastTalkIdxMap:    make(map[*model.Agent]int),
		lastWhisperIdxMap: make(map[*model.Agent]int),
		obs:               observer.NoopObserver{},
	}
}

func (g *Game) Start() (winSide model.Team) {
	// panicをこのゲーム内に閉じ込める。エージェントを閉じてOnGameEndまで通知し、
	// 呼び出し元のマッチ処理とsinkの後始末が止まらないようにする。
	defer func() {
		if r := recover(); r != nil {
			slog.Error("ゲーム進行中にpanicが発生したため、ゲームを異常終了します",
				"id", g.id, "panic", r, "stack", string(debug.Stack()))
			g.closeAllAgents()
			func() {
				defer func() {
					if r2 := recover(); r2 != nil {
						slog.Error("ゲーム終了処理中にpanicが発生しました", "id", g.id, "panic", r2)
					}
				}()
				g.obs.OnGameEnd(g.id, model.T_NONE, g.gameState())
			}()
			g.isFinished.Store(true)
			winSide = model.T_NONE
		}
	}()

	slog.Info("ゲームを開始します", "id", g.id)
	g.obs.OnGameStart(g.id, model.ViewsOf(g.agents), g.gameState())
	g.obs.OnPublicPhase(g.id, model.PublicPhaseDayDiscussion, g.currentDay)
	g.requestToEveryone(model.R_INITIALIZE)
	for {
		// 昼で決着がついた場合は夜を丸ごと実行しない。
		// その日の追放結果をFINISHパケットに載せるため、日付進行自体は行う。
		finished := g.progressDay() || g.progressNight()
		gameStatus := g.getCurrentGameStatus().NextDay()
		g.gameStatuses[g.currentDay+1] = &gameStatus
		g.currentDay++
		slog.Info("日付が進みました", "id", g.id, "day", g.currentDay)
		if finished {
			break
		}
		if g.ruleset.MaxDay() >= 0 && g.currentDay >= g.ruleset.MaxDay()+1 {
			slog.Info("最大日数に達したため、ゲームを終了します", "id", g.id, "day", g.currentDay)
			break
		}
		if g.shouldFinish() {
			break
		}
	}
	g.requestToEveryone(model.R_FINISH)
	g.obs.OnDayStatus(g.id, g.currentDay, g.agentStatuses())
	villagers, werewolves := util.CountAliveTeams(g.getCurrentGameStatus().StatusMap)
	g.obs.OnResult(g.id, g.currentDay, villagers, werewolves, g.winSide)
	g.closeAllAgents()
	g.obs.OnPublicPhase(g.id, model.PublicPhaseFinished, g.currentDay)
	g.obs.OnGameEnd(g.id, g.winSide, g.gameState())
	slog.Info("ゲームが終了しました", "id", g.id, "winSide", g.winSide)
	g.isFinished.Store(true)
	return g.winSide
}

// errorThreshold はエラー0件で打ち切らないよう、切り上げて下限を1にする。
func errorThreshold(agentCount int, ratio float64) int {
	// 浮動小数の誤差で整数の積が切り上がらないように引く。
	return max(1, int(math.Ceil(float64(agentCount)*ratio-1e-9)))
}

func (g *Game) shouldFinish() bool {
	if util.CalcHasErrorAgents(g.agents) >= errorThreshold(len(g.agents), g.ruleset.MaxContinueErrorRatio()) {
		slog.Warn("エラーが多発したため、ゲームを終了します", "id", g.id)
		return true
	}
	g.winSide = util.CalcWinSideTeam(g.getCurrentGameStatus().StatusMap)
	if g.winSide != model.T_NONE {
		slog.Info("勝利チームが決定したため、ゲームを終了します", "id", g.id)
		return true
	}
	return false
}

// progressDay は昼セクションを実行し、ゲーム終了判定が出たらtrueを返す。
func (g *Game) progressDay() bool {
	slog.Info("昼セクションを開始します", "id", g.id, "day", g.currentDay)
	g.isDaytime = true
	g.obs.OnPublicPhase(g.id, model.PublicPhaseDayDiscussion, g.currentDay)
	g.requestToEveryone(model.R_DAILY_INITIALIZE)
	g.obs.OnDayStatus(g.id, g.currentDay, g.agentStatuses())

	for _, phase := range g.ruleset.DayPhases() {
		if phase.OnlyDay != nil && *phase.OnlyDay != g.currentDay {
			slog.Info("実行対象の日ではないため、フェーズをスキップします", "id", g.id, "day", g.currentDay, "phase", phase.Name)
			continue
		}
		if phase.ExceptDay != nil && *phase.ExceptDay == g.currentDay {
			slog.Info("除外対象の日であるため、フェーズをスキップします", "id", g.id, "day", g.currentDay, "phase", phase.Name)
			continue
		}
		slog.Info("昼セクションのフェーズを開始します", "id", g.id, "day", g.currentDay, "phase", phase.Name)
		g.executePhase(phase.Actions)
		if g.shouldFinish() {
			return true
		}
	}

	slog.Info("昼セクションを終了します", "id", g.id, "day", g.currentDay)
	return false
}

// progressNight は夜セクションを実行し、ゲーム終了判定が出たらtrueを返す。
func (g *Game) progressNight() bool {
	slog.Info("夜セクションを開始します", "id", g.id, "day", g.currentDay)
	g.isDaytime = false
	g.obs.OnPublicPhase(g.id, model.PublicPhaseNight, g.currentDay)
	g.requestToEveryone(model.R_DAILY_FINISH)

	for _, phase := range g.ruleset.NightPhases() {
		if phase.OnlyDay != nil && *phase.OnlyDay != g.currentDay {
			slog.Info("実行対象の日ではないため、フェーズをスキップします", "id", g.id, "day", g.currentDay, "phase", phase.Name)
			continue
		}
		if phase.ExceptDay != nil && *phase.ExceptDay == g.currentDay {
			slog.Info("除外対象の日であるため、フェーズをスキップします", "id", g.id, "day", g.currentDay, "phase", phase.Name)
			continue
		}
		slog.Info("夜セクションのフェーズを実行します", "id", g.id, "day", g.currentDay, "phase", phase.Name)
		g.executePhase(phase.Actions)
		if g.shouldFinish() {
			return true
		}
	}

	slog.Info("夜セクションを終了します", "id", g.id, "day", g.currentDay)
	return false
}

func (g *Game) nextPublicTurnID() string {
	g.publicTurnSeq++
	return fmt.Sprintf("day-%d-turn-%d", g.currentDay, g.publicTurnSeq)
}

func (g *Game) executePhase(actions []string) {
	for _, action := range actions {
		switch action {
		case "talk":
			g.doTalk()
		case "whisper":
			g.doWhisper()
		case "execution":
			g.doExecution()
		case "divine":
			g.doDivine()
		case "guard":
			g.doGuard()
		case "attack":
			g.doAttack()
		default:
			slog.Warn("不明なアクションです", "action", action)
		}
	}
}

func (g *Game) GetID() string {
	return g.id
}

// nilのときはNoopに差し替え、Gameが常に非nilのobserverを保つ。
func (g *Game) SetObserver(o observer.GameObserver) {
	if o == nil {
		o = observer.NoopObserver{}
	}
	g.obs = o
}
