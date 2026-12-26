package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/aiwolfdial/aiwolf-nlp-server/store"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestRoomSubstitution(t *testing.T) {
	for _, tc := range []struct{ kind, request string }{
		{"退室", "TALK"}, {"切断", "VOTE"}, {"無応答", "TALK"}, {"自由発言中の切断", "TALK_PHASE_START"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			cfg := testConfig(t, true, false)
			defaults, err := model.LoadFromPath("../config/default_5.yml")
			require.NoError(t, err)
			cfg.Game, cfg.Logic = defaults.Game, defaults.Logic
			cfg.Server.Web.PublicURL = "https://game.example"
			cfg.Server.Timeout.Action = 700 * time.Millisecond
			cfg.Server.Timeout.Acceptable = 50 * time.Millisecond
			if tc.request == "TALK_PHASE_START" {
				duration := time.Second
				cfg.Game.Talk.Duration = &duration
				cfg.Game.Whisper.Duration = &duration
			}
			s, url := newTestServer(t, cfg)
			web := s.buildWebRouter()
			defer s.agents.Close()
			m := s.roomManager
			host, _ := m.GetOrCreateSession("")
			r, err := m.CreateRoom(host, room.CreateParams{UserName: "主", AgentCount: 5})
			require.NoError(t, err)
			done := make(chan struct{})
			var clients sync.WaitGroup
			var finished, viewerLinks atomic.Int32
			reached := make(chan struct{})
			for i := 0; i < 5; i++ {
				sess := host
				if i != 0 {
					sess, _ = m.GetOrCreateSession("")
					_, err = m.Join(r, sess, fmt.Sprint(i), "participate", "", "", "")
					require.NoError(t, err)
				}
				conn := dial(t, r.InviteFor(sess, url, "https://game.example")["ws_url"].(string), nil)
				readName(t, conn)
				require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("AI%d", i))))
				clients.Go(func() {
					defer conn.Close()
					for {
						var p struct {
							Request string
							Info    struct {
								Agent     string
								ViewerURL string            `json:"viewer_url"`
								Status    map[string]string `json:"status_map"`
								Roles     map[string]string `json:"role_map"`
							}
						}
						if err := conn.ReadJSON(&p); err != nil {
							return
						}
						if p.Request == "INITIALIZE" && p.Info.ViewerURL == "https://game.example/#/rooms/"+r.ID {
							viewerLinks.Add(1)
						}
						if i == 0 && p.Request == tc.request {
							close(reached)
							if tc.kind == "退室" || tc.kind == "無応答" {
								continue
							}
							return
						}
						reply := ""
						switch p.Request {
						case "FINISH":
							finished.Add(1)
							return
						case "TALK", "WHISPER", "TALK_PHASE_START", "WHISPER_PHASE_START":
							reply = "Over"
						case "DIVINE", "GUARD", "ATTACK", "VOTE":
							for name, status := range p.Info.Status {
								if status == "ALIVE" && name != p.Info.Agent && !(p.Request == "ATTACK" && p.Info.Roles[name] == "WEREWOLF") {
									reply = name
									break
								}
							}
						case "NAME":
							// 中継がNAMEに答えても、期限の過ぎた手番で操作元を待ち続けない。
							reply = fmt.Sprintf("AI%d", i)
						}
						if reply != "" {
							if conn.WriteMessage(websocket.TextMessage, []byte(reply)) != nil {
								return
							}
						}
					}
				})
			}
			waitConnected(t, r, host, 5)
			require.NoError(t, m.Start(r, host))
			select {
			case <-reached:
			case <-time.After(4 * time.Second):
				t.Fatal("指定した手番に到達しませんでした")
			}
			if tc.kind == "退室" {
				req := httptest.NewRequest("POST", "/api/v1/rooms/"+r.ID+"/leave", strings.NewReader("{}"))
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: host.Token})
				rec := httptest.NewRecorder()
				web.ServeHTTP(rec, req)
				require.Equal(t, 200, rec.Code)
			}
			go func() { m.Wait(); clients.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				t.Fatal("代打後も対戦が終了しませんでした")
			}
			require.Equal(t, int32(4), finished.Load())
			require.Equal(t, int32(5), viewerLinks.Load())
			view := r.Project(host)
			require.Equal(t, "finished", view["status"])
			myIdx := 0
			for _, seat := range view["seats"].([]map[string]any) {
				if seat["is_mine"] == true {
					myIdx = seat["agent_idx"].(int)
					require.Equal(t, "local", seat["substitute"])
				} else {
					require.NotContains(t, seat, "substitute")
				}
			}
			out, err := m.Players.Profile(store.Device(host.Token))
			require.NoError(t, err)
			require.Equal(t, 1, out.Substituted)
			require.Zero(t, out.Games)
			events, _ := m.History(r, host, 0)
			voted := false
			for _, e := range events {
				if e.Type == "vote" && e.FromIdx != nil && *e.FromIdx == myIdx {
					voted = true
					require.NotEqual(t, myIdx, *e.ToIdx)
				}
			}
			require.True(t, voted, "交代中の投票が欠けました")
		})
	}
}
