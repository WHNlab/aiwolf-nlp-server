package test

import (
	"math/rand"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/transport"
)

const WebSocketExternalHost = "0.0.0.0"
const TestClientName = "aiwolf-nlp-viewer"

// 配役の移行や対戦ログがチェックイン済みのデータと他のテストに混ざらないようにする。
func startTestServer(t *testing.T, config *model.Config) {
	t.Helper()
	dir := t.TempDir()
	// CI で成果物を収集するときだけ、テスト終了後もログを残す。
	logDir := os.Getenv("AIWOLF_TEST_LOG_DIR")
	if logDir == "" {
		logDir = dir
	}
	config.JSONLogger.OutputDir = filepath.Join(logDir, "json")
	config.GameLogger.OutputDir = filepath.Join(logDir, "game")
	config.RealtimeBroadcaster.OutputDir = filepath.Join(logDir, "realtime")
	if config.Matching.IsOptimize {
		seed, err := os.ReadFile(config.Matching.OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		config.Matching.OutputPath = filepath.Join(dir, "matches.json")
		if err := os.WriteFile(config.Matching.OutputPath, seed, 0600); err != nil {
			t.Fatal(err)
		}
	}
	server, err := transport.NewServer(*config)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.RunContext(t.Context()); close(done) }()
	t.Cleanup(func() {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("テストサーバが異常終了しました: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("テストサーバが時間内に停止しませんでした")
		}
	})
	port := config.Server.WebSocket.Port
	if config.Server.Web.Enable {
		port = config.Server.Web.Port
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("テストサーバを起動できません: %v", err)
		default:
		}
		if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("テストサーバの待受が始まりません")
}

func launchAsyncServer(t *testing.T, config *model.Config) url.URL {
	if _, exists := os.LookupEnv("GITHUB_ACTIONS"); exists {
		config.Server.WebSocket.Host = WebSocketExternalHost
	}
	config.Server.WebSocket.Port = getAvailableTcpPort(config.Server.WebSocket.Host)
	startTestServer(t, config)
	t.Parallel()
	return url.URL{Scheme: "ws", Host: config.Server.WebSocket.Host + ":" + strconv.Itoa(config.Server.WebSocket.Port), Path: "/ws"}
}

func getAvailableTcpPort(host string) int {
	rand := rand.New(rand.NewSource(time.Now().UnixNano()))
	port := rand.Intn(65535-49152+1) + 49152
	for {
		listener, err := net.Listen("tcp", host+":"+strconv.Itoa(port))
		if err == nil {
			listener.Close()
			break
		}
		port = rand.Intn(65535-49152+1) + 49152
	}
	return port
}

func executeSelfMatchGame(t *testing.T, config *model.Config, handlers map[model.Request]func(tc TestClient) (string, error)) {
	u := launchAsyncServer(t, config)
	t.Logf("サーバを起動しました: %s", u.String())

	clients := make([]*TestClient, config.Game.AgentCount)
	for i := range config.Game.AgentCount {
		client, err := NewTestClient(t, u, TestClientName, handlers)
		if err != nil {
			t.Fatalf("クライアントの初期化に失敗しました: %v", err)
		}
		clients[i] = client
		defer clients[i].close()
	}

	for _, client := range clients {
		select {
		case <-client.done:
			t.Log("done")
		case <-time.After(5 * time.Minute):
			t.Fatalf("timeout")
		}
	}
	t.Log("ゲームが終了しました")
}

func executeGame(t *testing.T, names []string, config *model.Config, handlers map[model.Request]func(tc TestClient) (string, error)) {
	u := launchAsyncServer(t, config)
	t.Logf("サーバを起動しました: %s", u.String())

	clients := make([]*TestClient, config.Game.AgentCount)
	for i := range config.Game.AgentCount {
		client, err := NewTestClient(t, u, names[i], handlers)
		if err != nil {
			t.Fatalf("クライアントの初期化に失敗しました: %v", err)
		}
		clients[i] = client
		defer clients[i].close()
	}

	for _, client := range clients {
		select {
		case <-client.done:
			t.Log("done")
		case <-time.After(5 * time.Minute):
			t.Fatalf("timeout")
		}
	}
	t.Log("ゲームが終了しました")
}
