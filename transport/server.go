package transport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/matchmaking"
	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer/livestate"
	"github.com/aiwolfdial/aiwolf-nlp-server/orchestrator"
	"github.com/aiwolfdial/aiwolf-nlp-server/rental"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/aiwolfdial/aiwolf-nlp-server/service"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
	"github.com/gorilla/websocket"
)

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	// httpShutdownTimeout は切れないSSE接続などを打ち切るまでの猶予。
	httpShutdownTimeout = 5 * time.Second
)

type Server struct {
	config              model.Config
	upgrader            websocket.Upgrader
	manager             *orchestrator.GameManager
	roomManager         *room.Manager
	rentalManager       *rental.Manager
	closeRental         func() // ゲーム終了後に呼ぶことをテストで確認できるようにする
	liveState           *livestate.LiveState
	jsonLogger          *service.JSONLogger
	gameLogger          *service.GameLogger
	realtimeBroadcaster *service.RealtimeBroadcaster
	ttsBroadcaster      *service.TTSBroadcaster
}

func NewServer(config model.Config) (*Server, error) {
	if raw := config.Server.WebSocket.PublicURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("公開WebSocket URLには認証情報・クエリなしのws://またはwss:// URLを指定してください")
		}
	}
	server := &Server{
		config: config,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
		liveState: livestate.New(),
	}
	gameSettings, err := model.NewSetting(config)
	if err != nil {
		return nil, errors.New("ゲーム設定の作成に失敗しました")
	}
	if config.JSONLogger.Enable {
		server.jsonLogger = service.NewJSONLogger(config)
	}
	if config.GameLogger.Enable {
		server.gameLogger = service.NewGameLogger(config)
	}
	if config.TTSBroadcaster.Enable {
		server.ttsBroadcaster = service.NewTTSBroadcaster(config)
	}
	if config.RealtimeBroadcaster.Enable {
		server.realtimeBroadcaster = service.NewRealtimeBroadcaster(config)
	}
	var matchOptimizer *matchmaking.MatchOptimizer
	if config.Matching.IsOptimize {
		matchOptimizer, err = matchmaking.NewMatchOptimizer(config)
		if err != nil {
			return nil, errors.New("マッチオプティマイザの作成に失敗しました")
		}
	}
	server.manager = orchestrator.NewGameManager(config, gameSettings, matchmaking.NewWaitingRoom(config), matchOptimizer, server.newObserver)
	if config.Server.Web.Enable {
		server.roomManager = room.NewManager(config, server.newObserver)
		if err := server.roomManager.InitArchive(); err != nil {
			return nil, err
		}
		// レンタルAIはWebルームにのみ適用する。OPENAI_API_KEY未設定なら
		// ドライバ自体は登録するが Available() が false を返す。
		dataDir := os.Getenv("AIWOLF_DATA_DIR")
		if dataDir == "" {
			dataDir = filepath.Join("data")
		}
		server.rentalManager = rental.NewManager(config, os.Getenv("OPENAI_API_KEY"), dataDir)
		server.roomManager.SetRentalDriver(server.rentalManager)
		server.closeRental = server.rentalManager.Close
	}
	return server, nil
}

func (s *Server) newObserver() observer.GameObserver {
	var observers []observer.GameObserver
	if s.jsonLogger != nil {
		observers = append(observers, s.jsonLogger.AsObserver())
	}
	if s.gameLogger != nil {
		observers = append(observers, s.gameLogger.AsObserver())
	}
	if s.realtimeBroadcaster != nil {
		observers = append(observers, s.realtimeBroadcaster.AsObserver())
	}
	if s.ttsBroadcaster != nil {
		observers = append(observers, s.ttsBroadcaster.AsObserver())
	}
	if s.liveState != nil {
		observers = append(observers, s.liveState)
	}
	return observer.NewComposite(observers...)
}

func (s *Server) Run() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer stop()
	s.serve(ctx)
}

// serve は ctx が終了するまで待ち受け、進行中のゲームを終えてから戻る。
func (s *Server) serve(ctx context.Context) {
	wsAddr := s.config.Server.WebSocket.Host + ":" + strconv.Itoa(s.config.Server.WebSocket.Port)
	servers := []*http.Server{newHTTPServer(wsAddr, s.buildRouter().Handler())}
	slog.Info("AI用WebSocketサーバを起動します", "addr", wsAddr)
	if s.config.Server.Web.Enable && s.roomManager != nil {
		webAddr := s.config.Server.Web.Host + ":" + strconv.Itoa(s.config.Server.Web.Port)
		servers = append(servers, newHTTPServer(webAddr, s.buildWebRouter().Handler()))
		slog.Info("Webサーバを起動します", "addr", webAddr)
	}

	errCh := make(chan error, len(servers))
	for _, srv := range servers {
		go func() {
			errCh <- srv.ListenAndServe()
		}()
	}

	select {
	case err := <-errCh:
		slog.Error("サーバの起動に失敗しました", "error", err)
		for _, srv := range servers {
			srv.Close()
		}
		return
	case <-ctx.Done():
		slog.Info("シグナルを受信しました")
	}

	// 対戦中のAIや観戦者のため、ゲームが終わるまでは待ち受けを続ける。
	s.drain()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			srv.Close()
		}
	}
}

// drain は受付を止め、全ゲームの終了後にレンタルAIを停止する。
func (s *Server) drain() {
	s.manager.BeginShutdown()
	if s.roomManager != nil {
		s.roomManager.BeginShutdown()
	}
	s.manager.WaitAllFinished()
	if s.roomManager != nil {
		s.roomManager.Wait()
	}
	if s.closeRental != nil {
		s.closeRental()
	}
}

// WriteTimeout は SSE を切ってしまうため設定しない。
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
}

func (s *Server) handleConnections(w http.ResponseWriter, r *http.Request) {
	if s.manager.IsShuttingDown() {
		slog.Warn("シグナルを受信したため、新しい接続を受け付けません")
		http.Error(w, "サーバは停止準備中です", http.StatusServiceUnavailable)
		return
	}
	header := r.Header.Clone()
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("クライアントのアップグレードに失敗しました", "error", err)
		return
	}
	newConnection := model.NewConnection
	if s.roomManager != nil && r.URL.Query().Get("room_id") != "" {
		newConnection = model.NewRoomConnection
	}
	conn, err := newConnection(ws, &header)
	if err != nil {
		slog.Error("クライアントの接続に失敗しました", "error", err)
		if errors.Is(err, model.ErrInvalidBotName) {
			ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "Bot名は1〜6文字。Over/Skip/Noneは使用不可"))
		}
		ws.Close()
		return
	}
	if s.config.Server.Authentication.Enable {
		token := r.URL.Query().Get("token")
		if token != "" {
			if !util.IsValidPlayerToken(os.Getenv("SECRET_KEY"), token, conn.TeamName) {
				slog.Warn("トークンが無効です", "team_name", conn.TeamName)
				conn.Conn.Close()
				slog.Info("クライアントの接続を切断しました", "team_name", conn.TeamName)
				return
			}
		} else {
			token = strings.ReplaceAll(conn.Header.Get("Authorization"), "Bearer ", "")
			if !util.IsValidPlayerToken(os.Getenv("SECRET_KEY"), token, conn.TeamName) {
				slog.Warn("トークンが無効です", "team_name", conn.TeamName)
				conn.Conn.Close()
				slog.Info("クライアントの接続を切断しました", "team_name", conn.TeamName)
				return
			}
		}
	}

	// seat_token付き接続はルームの席に割り当てる。無ければ従来の待機部屋へ。
	if s.roomManager != nil {
		if roomID := r.URL.Query().Get("room_id"); roomID != "" {
			token := r.URL.Query().Get("seat_token")
			if err := s.roomManager.AgentJoin(roomID, token, conn); err != nil {
				slog.Warn("席への参加を拒否しました", "error", err)
				conn.Conn.Close()
				return
			}
			// 接続は席に保持され、ゲーム開始まで待機する。
			return
		}
	}

	s.manager.TryStartGame(*conn)
}
