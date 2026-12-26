package transport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/stretchr/testify/require"
)

type object = map[string]any

func TestAgentGame(t *testing.T) {
	for _, tc := range []struct {
		config string
		remote bool
		count  int
	}{{"default_5", false, 5}, {"default_5", true, 7}, {"freeform_5", false, 5}, {"freeform_5", true, 7}} {
		remote := tc.remote
		t.Run(fmt.Sprintf("%s/%d人/mcp=%v", tc.config, tc.count, remote), func(t *testing.T) {
			cfg, err := model.LoadFromPath("../config/" + tc.config + ".yml")
			require.NoError(t, err)
			t.Setenv("AIWOLF_DATA_DIR", t.TempDir())
			t.Setenv("AIWOLF_REPLAY_DIR", t.TempDir())
			t.Setenv("OPENAI_API_KEY", "")
			cfg.JSONLogger.OutputDir = t.TempDir()
			cfg.GameLogger.OutputDir = t.TempDir()
			cfg.RealtimeBroadcaster.OutputDir = t.TempDir()
			cfg.Server.Timeout.Action = 5 * time.Second
			cfg.Server.Web.PublicURL = ""
			cfg.Server.WebSocket.Host = "127.0.0.1"
			ws := httptest.NewUnstartedServer(nil)
			cfg.Server.WebSocket.Port = ws.Listener.Addr().(*net.TCPAddr).Port
			s, err := NewServer(*cfg)
			require.NoError(t, err)
			ws.Config.Handler = s.buildRouter()
			ws.Start()
			defer ws.Close()
			web := httptest.NewTLSServer(s.buildWebRouter())
			defer web.Close()
			defer s.agents.Close()
			rm := s.roomManager
			host, _ := rm.GetOrCreateSession("")
			r, err := rm.CreateRoom(host, room.CreateParams{UserName: "host", AgentCount: tc.count})
			require.NoError(t, err)
			send := func(path, token, cookie string, in object, want int) object {
				method := "POST"
				if in == nil {
					method = "GET"
				}
				data, err := json.Marshal(in)
				require.NoError(t, err)
				req, err := http.NewRequest(method, web.URL+path, bytes.NewReader(data))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				if cookie != "" {
					req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
				}
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				resp, err := web.Client().Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				var out object
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
				require.Equal(t, want, resp.StatusCode, "%v", out)
				return out
			}
			invite := func(owner *room.Session) string {
				out := send("/api/v1/rooms/"+r.ID+"/agent-invite", "", owner.Token, object{}, 200)
				require.Equal(t, web.URL, out["base_url"])
				require.Equal(t, web.URL+"/#/rooms/"+r.ID, out["viewer_url"])
				require.NotContains(t, out, "seat_token")
				return out["code"].(string)
			}
			call := func(op, token string, in object) object {
				if remote {
					if token != "" {
						in["session"] = token
					}
					out := send("/mcp", "", "", object{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": object{"name": op, "arguments": in}}, 200)
					require.Contains(t, out, "result")
					result := out["result"].(object)
					require.Contains(t, result, "structuredContent", "%v", result)
					return result["structuredContent"].(object)
				}
				path := "/agent/v1/"
				switch op {
				case "join_game":
					path += "join"
				case "act":
					path += "act"
				case "wait_for_action":
					path += fmt.Sprintf("wait?after=%v&wait=0", in["after"])
					in = nil
				case "get_state":
					path += "state"
					in = nil
				}
				return send(path, token, "", in, 200)
			}
			guest, _ := rm.GetOrCreateSession("")
			_, err = rm.Join(r, guest, "guest", "participate", "", "", "")
			require.NoError(t, err)
			path := "/api/v1/rooms/" + r.ID
			issued := send(path+"/agent-invite", "", guest.Token, object{}, 200)
			stale := issued["code"].(string)
			require.NotEmpty(t, issued["invite_id"])
			status := send(path, "", guest.Token, nil, 200)
			require.Equal(t, issued["invite_id"], status["viewer"].(object)["agent_invite_id"])
			raw, _ := json.Marshal(status)
			require.NotContains(t, string(raw), stale)
			require.Empty(t, send(path, "", host.Token, nil, 200)["viewer"].(object)["agent_invite_id"])
			reuse := object{"reuse_id": issued["invite_id"]}
			require.Equal(t, stale, send(path+"/agent-invite", "", guest.Token, reuse, 200)["code"])
			require.NoError(t, rm.Leave(r, guest))
			send("/agent/v1/join", "", "", object{"name": "guest", "code": stale}, 403)
			tokens := make([]string, tc.count)
			cursors := make([]int, tc.count)
			for i := range tokens {
				owner := host
				if i != 0 {
					owner, _ = rm.GetOrCreateSession("")
					_, err = rm.Join(r, owner, fmt.Sprint(i), "participate", "", "", "")
					require.NoError(t, err)
				}
				in := object{"name": fmt.Sprintf("AI%d", i), "code": invite(owner)}
				joined := call("join_game", "", in)
				require.Equal(t, web.URL+"/#/rooms/"+r.ID, joined["viewer_url"])
				tokens[i] = joined["session"].(string)
				send("/agent/v1/join", "", "", in, 403)
			}
			require.Eventually(t, func() bool { return r.Project(host)["connected"] == tc.count }, 3*time.Second, 10*time.Millisecond)
			require.NoError(t, rm.Start(r, host))
			old := tokens[0]
			resume := send(path+"/agent-invite", "", host.Token, object{}, 200)
			tokens[0] = call("join_game", "", object{"name": "AI0", "code": resume["code"]})["session"].(string)
			viewer := send(path, "", host.Token, nil, 200)["viewer"].(object)
			require.Empty(t, viewer["agent_invite_id"])
			require.Equal(t, true, viewer["can_invite_agent"])
			reissued := send(path+"/agent-invite", "", host.Token, object{"reuse_id": resume["invite_id"]}, 200)
			require.NotEqual(t, resume["code"], reissued["code"])
			send("/agent/v1/state", old, "", nil, 401)
			state := call("get_state", tokens[0], object{})
			require.Contains(t, state, "history")
			require.Equal(t, web.URL+"/#/rooms/"+r.ID, state["viewer_url"])
			deadline := time.Now().Add(15 * time.Second)
			finished, spoken := 0, 0
			for finished < tc.count {
				require.True(t, time.Now().Before(deadline), "試合が完了しません")
				for i, token := range tokens {
					if token == "" {
						continue
					}
					out := call("wait_for_action", token, object{"after": cursors[i], "wait": 0})
					cursors[i] = int(out["cursor"].(float64))
					if out["finished"] == true {
						tokens[i] = ""
						finished++
						continue
					}
					if info, ok := out["info"].(object); ok {
						roles := info["role_map"].(object)
						require.Contains(t, roles, info["agent"])
						if roles[info["agent"].(string)] == "WEREWOLF" {
							require.Len(t, roles, cfg.Logic.Roles[tc.count]["WEREWOLF"])
							for _, role := range roles {
								require.Equal(t, "WEREWOLF", role)
							}
						} else {
							require.Len(t, roles, 1)
							raw, _ := json.Marshal(out["events"])
							require.NotContains(t, string(raw), "whisper_history")
							require.NotContains(t, string(raw), "new_whisper")
						}
					}
					p, ok := out["pending"].(object)
					if !ok {
						continue
					}
					a := object{"request_id": p["request_id"], "note": "個別メモ"}
					if p["action"] == "TALK" || p["action"] == "WHISPER" {
						a["text"] = "Over"
						if tc.config == "freeform_5" && p["action"] == "TALK" {
							info := out["info"].(object)
							require.Positive(t, info["remain_count"])
							if i == 0 {
								a["expression"] = "think"
								a["text"] = "発言します"
								spoken++
							} else {
								a["text"] = " Over "
							}
						}
					} else {
						a["target"] = p["targets"].([]any)[0]
					}
					require.Equal(t, call("act", token, a), call("act", token, a))
					if !remote {
						a["note"] = "異なるメモ"
						send("/agent/v1/act", token, "", a, 409)
					}
				}
			}
			rm.Wait()
			profile := send("/api/v1/profile", "", host.Token, nil, 200)
			require.Equal(t, float64(1), profile["games"])
			require.Zero(t, profile["substituted"])
			require.Zero(t, send("/api/v1/profile", "", guest.Token, nil, 200)["games"])
			result := send(path, "", host.Token, nil, 200)
			require.Equal(t, profile["win_rate"], result["viewer"].(object)["stats"].(object)["win_rate"])
			require.NotContains(t, send(path, "", guest.Token, nil, 200)["viewer"].(object), "stats")
			key := send("/api/v1/profile/stats-key", "", host.Token, object{"enabled": true}, 200)["stats_key"].(string)
			var stats object
			if remote {
				stats = call("get_stats", "", object{"stats_key": key})
			} else {
				stats = send("/agent/v1/stats", key, "", nil, 200)
			}
			require.Equal(t, profile["win_rate"], stats["stats"].(object)["win_rate"])
			if tc.config == "freeform_5" {
				require.GreaterOrEqual(t, spoken, cfg.Game.Talk.MaxCount.PerAgent)
				events, _ := rm.History(r, nil, 0)
				count := 0
				for _, e := range events {
					if e.Type == "talk" && e.Text == "発言します" {
						require.Equal(t, "think", e.Expression)
						count++
					}
				}
				require.Equal(t, spoken, count)
			}
		})
	}
}

func TestAgentJoinLimit(t *testing.T) {
	cfg, err := model.LoadFromPath("../config/default_5.yml")
	require.NoError(t, err)
	s := &Server{config: *cfg}
	router := s.buildWebRouter()
	for i := 0; i <= 30; i++ {
		req := httptest.NewRequest("POST", "/agent/v1/join", strings.NewReader(`{"name":"Muse","code":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if i < 30 {
			require.Equal(t, 403, w.Code)
		} else {
			require.Equal(t, 429, w.Code)
		}
	}
}

func TestAgentPublicURL(t *testing.T) {
	cfg, err := model.LoadFromPath("../config/default_5.yml")
	require.NoError(t, err)
	t.Setenv("PUBLIC_WEB_URL", "https://game.example.org/")
	cfg.ApplyEnvOverrides()
	s := &Server{config: *cfg, roomManager: room.NewManager(*cfg, nil)}
	owner, _ := s.roomManager.GetOrCreateSession("")
	r, err := s.roomManager.CreateRoom(owner, room.CreateParams{UserName: "host", AgentCount: 5})
	require.NoError(t, err)
	router := s.buildWebRouter()
	req := httptest.NewRequest("POST", "http://internal/api/v1/rooms/"+r.ID+"/agent-invite", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: owner.Token})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"base_url":"https://game.example.org"`)
	require.NotContains(t, w.Body.String(), "seat_token")
	for _, bad := range []string{"ftp://example.org", "https://user@example.org", "https://example.org/?token=x", "https://example.org/path"} {
		cfg.Server.Web.PublicURL = bad
		_, err := NewServer(*cfg)
		require.Error(t, err)
	}
}
