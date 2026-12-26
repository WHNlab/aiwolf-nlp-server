package transport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/aiwolfdial/aiwolf-nlp-server/agentsession"
	"github.com/aiwolfdial/aiwolf-nlp-server/matchmaking"
	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer"
	"github.com/aiwolfdial/aiwolf-nlp-server/observer/livestate"
	"github.com/aiwolfdial/aiwolf-nlp-server/orchestrator"
	"github.com/aiwolfdial/aiwolf-nlp-server/rental"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/aiwolfdial/aiwolf-nlp-server/service"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/aiwolfdial/aiwolf-nlp-server/util"
	"github.com/gorilla/websocket"
)

const (
	// maxMessageSize は1メッセージの受信上限。発言を含め十分な大きさに抑える。
	maxMessageSize = 64 * 1024
	// defaultNameTimeout は NAME 応答を待つ上限。
	defaultNameTimeout = 10 * time.Second
	readHeaderTimeout  = 10 * time.Second
	idleTimeout        = 120 * time.Second
	// httpShutdownTimeout は切れないSSE接続などを打ち切るまでの猶予。
	httpShutdownTimeout = 5 * time.Second
)

type Server struct {
	config              model.Config
	upgrader            websocket.Upgrader
	manager             *orchestrator.GameManager
	agents              *agentsession.Manager
	roomManager         *room.Manager
	rentalManager       *rental.Manager
	closeRental         func() // ゲーム終了後に呼ぶことをテストで確認できるようにする
	secretKey           string // 認証有効時のみ、起動時に読んで保持する
	nameTimeout         time.Duration
	allowedOrigins      []string
	cloudflareLimits    *cloudflareLimits
	liveState           *livestate.LiveState
	jsonLogger          *service.JSONLogger
	gameLogger          *service.GameLogger
	realtimeBroadcaster *service.RealtimeBroadcaster
	ttsBroadcaster      *service.TTSBroadcaster
}

func NewServer(config model.Config) (*Server, error) {
	if raw := config.Server.Web.PublicURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || raw != u.Scheme+"://"+u.Host && raw != u.Scheme+"://"+u.Host+"/" {
			return nil, errors.New("公開Web URLにはhttpまたはhttpsのオリジンを指定してください")
		}
	}
	if raw := config.Server.WebSocket.PublicURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("公開WebSocket URLには認証情報・クエリなしのws://またはwss:// URLを指定してください")
		}
	}
	allowedOrigins, err := normalizeAllowedOrigins(config.Server.AllowedOrigins)
	if err != nil {
		return nil, err
	}
	server := &Server{
		config:         config,
		allowedOrigins: allowedOrigins,
		liveState:      livestate.New(),
		nameTimeout:    defaultNameTimeout,
	}
	if config.Server.Web.Enable {
		server.cloudflareLimits, err = newCloudflareLimits(os.Getenv("AIWOLF_CLOUDFLARED_IPS"), config.Server.Web.PublicURL)
		if err != nil {
			return nil, err
		}
	}
	server.upgrader.CheckOrigin = server.originAllowed
	if config.Server.Authentication.Enable {
		server.secretKey = os.Getenv("SECRET_KEY")
		if len(server.secretKey) < util.MinSecretLength {
			return nil, fmt.Errorf("認証を有効にする場合は SECRET_KEY に%dバイト以上の値を設定してください", util.MinSecretLength)
		}
	}
	gameSettings, err := model.NewSetting(config)
	if err != nil {
		return nil, fmt.Errorf("ゲーム設定の作成に失敗しました: %w", err)
	}
	if config.JSONLogger.Enable {
		server.jsonLogger = service.NewJSONLogger(config)
	}
	if config.GameLogger.Enable {
		server.gameLogger = service.NewGameLogger(config)
	}
	if config.TTSBroadcaster.Enable {
		server.ttsBroadcaster = service.NewTTSBroadcaster(config)
		if err := server.ttsBroadcaster.Start(); err != nil {
			return nil, err
		}
	}
	if config.RealtimeBroadcaster.Enable {
		server.realtimeBroadcaster, err = service.NewRealtimeBroadcaster(config)
		if err != nil {
			return nil, fmt.Errorf("リアルタイム配信の初期化に失敗しました: %w", err)
		}
	}
	var matchOptimizer *matchmaking.MatchOptimizer
	if config.Matching.IsOptimize {
		matchOptimizer, err = matchmaking.NewMatchOptimizer(config)
		if err != nil {
			return nil, fmt.Errorf("マッチオプティマイザの作成に失敗しました: %w", err)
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
		server.roomManager.Players, err = store.NewPlayers(filepath.Join(dataDir, "players"))
		if err != nil {
			return nil, fmt.Errorf("戦績の保存先を初期化できません: %w", err)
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

// Run はシグナルを受けるまで待ち受ける。待受に失敗した場合はエラーを返す。
func (s *Server) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer stop()
	return s.RunContext(ctx)
}

// RunContext は ctx が終了するまで待ち受け、進行中のゲームを終えてから戻る。
func (s *Server) RunContext(ctx context.Context) error {
	servers, listeners, err := s.listen()
	if err != nil {
		return err
	}
	return s.serveListeners(ctx, servers, listeners)
}

// listen はすべてのポートの確保に成功した場合だけ待受を返す。
func (s *Server) listen() ([]*http.Server, []net.Listener, error) {
	wsAddr := s.config.Server.WebSocket.Host + ":" + strconv.Itoa(s.config.Server.WebSocket.Port)
	names := []string{"AI用WebSocketサーバ"}
	servers := []*http.Server{newHTTPServer(wsAddr, s.buildRouter().Handler())}
	if s.config.Server.Web.Enable && s.roomManager != nil {
		webAddr := s.config.Server.Web.Host + ":" + strconv.Itoa(s.config.Server.Web.Port)
		names = append(names, "Webサーバ")
		servers = append(servers, newHTTPServer(webAddr, s.buildWebRouter().Handler()))
	}

	var listeners []net.Listener
	for i, srv := range servers {
		ln, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			for _, opened := range listeners {
				opened.Close()
			}
			return nil, nil, fmt.Errorf("%sの待受に失敗しました: %w", names[i], err)
		}
		listeners = append(listeners, ln)
	}
	for i, srv := range servers {
		slog.Info(names[i]+"を起動しました", "addr", srv.Addr)
	}
	return servers, listeners, nil
}

func (s *Server) serveListeners(ctx context.Context, servers []*http.Server, listeners []net.Listener) error {
	errCh := make(chan error, len(servers))
	for i, srv := range servers {
		go func() {
			errCh <- srv.Serve(listeners[i])
		}()
	}

	var serveErr error
	select {
	case err := <-errCh:
		slog.Error("待受が停止したため、進行中のゲームを終えてから停止します", "error", err)
		serveErr = fmt.Errorf("待受が停止しました: %w", err)
	case <-ctx.Done():
		slog.Info("サーバの停止を開始します")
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
	return serveErr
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
	if s.realtimeBroadcaster != nil {
		s.realtimeBroadcaster.Close()
	}
	if s.ttsBroadcaster != nil {
		s.ttsBroadcaster.Close()
	}
	if s.agents != nil {
		s.agents.Close()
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
	query := r.URL.Query()
	roomID := query.Get("room_id")
	// ルーム接続は必ず席への割り当てで終わる。待機部屋へ流れる接続は JWT 認証を省かない。
	isRoom := s.roomManager != nil && roomID != ""

	// 未認証の接続にソケットを占有させないよう、検証できるものは Upgrade 前に確認する。
	var playerToken string
	if isRoom {
		if err := s.checkSeat(roomID, query.Get("seat_token"), &header); err != nil {
			slog.Warn("席への参加を拒否しました", "error", err)
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
	} else if s.config.Server.Authentication.Enable {
		playerToken = query.Get("token")
		if playerToken == "" {
			playerToken = strings.ReplaceAll(header.Get("Authorization"), "Bearer ", "")
		}
		if !util.IsSignedPlayerToken(s.secretKey, playerToken) {
			slog.Warn("トークンが無効です", "remote_addr", r.RemoteAddr)
			http.Error(w, "トークンが無効です", http.StatusUnauthorized)
			return
		}
	}

	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("クライアントのアップグレードに失敗しました", "error", err)
		return
	}
	ws.SetReadLimit(maxMessageSize)
	ws.SetReadDeadline(time.Now().Add(s.nameTimeout))
	newConnection := model.NewConnection
	if isRoom {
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
	// NAMEの期限は接続生成時にPongの期限に切り替わる。解除はゲーム開始時に行う。
	// seat_token付き接続はルームの席に割り当てる。無ければ従来の待機部屋へ。
	if isRoom {
		if err := s.roomManager.AgentJoin(roomID, query.Get("seat_token"), conn); err != nil {
			slog.Warn("席への参加を拒否しました", "error", err)
			rejectConnection(conn.Conn, err.Error())
		}
		// 接続は席に保持され、ゲーム開始まで待機する。
		return
	}

	if s.config.Server.Authentication.Enable && !util.IsValidPlayerToken(s.secretKey, playerToken, conn.TeamName) {
		slog.Warn("トークンが無効です", "team_name", conn.TeamName)
		rejectConnection(conn.Conn, "トークンが無効です")
		slog.Info("クライアントの接続を切断しました", "team_name", conn.TeamName)
		return
	}

	s.manager.TryStartGame(*conn)
}

// rejectConnection は通信障害と区別して再接続を繰り返さないよう、理由を伝えて切断する。
func rejectConnection(ws *websocket.Conn, reason string) {
	// クローズフレームの本文は125バイトまで。
	for len(reason) > 123 {
		_, size := utf8.DecodeLastRuneInString(reason)
		reason = reason[:len(reason)-size]
	}
	ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, reason), time.Now().Add(time.Second))
	ws.Close()
}

// checkSeat は席に座らせずに、席トークンを検証する。
func (s *Server) checkSeat(roomID, seatToken string, header *http.Header) error {
	// AgentJoin は空のBot名を状態変更の直前で拒否するため、そこまで到達すれば検証済み。
	err := s.roomManager.AgentJoin(roomID, seatToken, &model.Connection{Header: header})
	if errors.Is(err, model.ErrInvalidBotName) {
		return nil
	}
	return err
}
