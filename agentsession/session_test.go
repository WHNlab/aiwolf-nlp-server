package agentsession

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestInviteExpiry(t *testing.T) {
	m := New("")
	defer m.Close()
	issue := func() string {
		invite, err := m.Invite("room", "seat", "", nil, func(bool) bool { return true })
		require.NoError(t, err)
		return invite.Code
	}
	old := issue()
	fresh := issue()
	m.invites[fresh].expires = time.Now().Add(-time.Second)
	for _, code := range []string{old, fresh} {
		_, err := m.Join(t.Context(), JoinInput{code, "Muse"})
		require.ErrorIs(t, err, ErrCode)
	}
}

func TestWaitAndDeadline(t *testing.T) {
	m := New("")
	s := &SeatSession{token: "test", changed: make(chan struct{}), history: make(map[int]map[string]any)}
	m.sessions[s.token] = s
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result := make(chan map[string]any, 1)
	go func() { out, _ := m.Wait(ctx, "test", 0, 45); result <- out }()
	select {
	case <-result:
		t.Fatal("通知前に待機が終了しました")
	case <-time.After(20 * time.Millisecond):
	}
	s.receive(packet{Request: "VOTE", Setting: map[string]any{"timeout": map[string]any{"action": float64(5000)}}, Info: map[string]any{
		"day": float64(2), "agent": "A", "status_map": map[string]any{"A": "ALIVE", "B": "ALIVE", "C": "DEAD"},
		"owner_messages": []any{"助言"}, "executed_agent": "C"}, Talks: []any{"発言"}})
	out := <-result
	require.NotNil(t, out)
	require.Equal(t, []string{"B"}, out["pending"].(map[string]any)["targets"])
	require.NotContains(t, out["info"], "owner_messages")
	require.Equal(t, []any{"助言"}, out["events"].([]packet)[0].Owner)
	state, err := m.State(ctx, "test")
	require.NoError(t, err)
	require.Equal(t, "C", state["history"].(map[int]map[string]any)[1]["executed_agent"])
	a := Action{ID: s.pending.id, Target: "C"}
	_, err = m.Act("test", a)
	require.ErrorIs(t, err, ErrInput)
	s.pending.deadline = time.Now().Add(-time.Second)
	a.Target = "B"
	_, err = m.Act("test", a)
	require.ErrorIs(t, err, ErrConflict)
	out, err = m.Wait(ctx, "test", 1, 0)
	require.NoError(t, err)
	require.Nil(t, out["pending"])
	_, err = m.Wait(ctx, "test", 1, 46)
	require.ErrorIs(t, err, ErrInput)
}

func TestFreeformPendingFollowsBroadcast(t *testing.T) {
	for _, kind := range []string{"TALK", "WHISPER"} {
		t.Run(kind, func(t *testing.T) {
			// 自分の発言が反映されるまでは、他人の発言を受けても次の手番を発行しない。
			ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				for {
					if _, _, err := conn.ReadMessage(); err != nil {
						return
					}
				}
			}))
			defer ws.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ws.URL, "http"), nil)
			require.NoError(t, err)
			defer conn.Close()
			m := New("")
			s := &SeatSession{conn: conn, token: "test", changed: make(chan struct{}), done: make(map[string]Action)}
			m.sessions[s.token] = s
			start := func(n float64) {
				s.receive(packet{Request: kind + "_PHASE_START", Setting: map[string]any{strings.ToLower(kind): map[string]any{"duration": float64(5000)}}, Info: map[string]any{"agent": "A", "remain_count": n}})
			}
			broadcast := func(agent string, n, length float64) {
				p := packet{Request: kind + "_BROADCAST", Info: map[string]any{"agent": "A", "remain_count": n, "remain_length": length}}
				msg := map[string]any{"agent": agent}
				if kind == "TALK" {
					p.Talk = msg
				} else {
					p.Whisper = msg
				}
				s.receive(p)
			}
			act := func(msg string) {
				t.Helper()
				require.NotNil(t, s.pending)
				a := Action{ID: s.pending.id, Text: msg}
				_, err := m.Act(s.token, a)
				require.NoError(t, err)
				_, err = m.Act(s.token, a)
				require.NoError(t, err)
				require.Nil(t, s.snapshot(s.cursor, false)["pending"])
			}
			start(0)
			require.Nil(t, s.pending)
			start(2)
			require.NotNil(t, s.pending)
			id, deadline := s.pending.id, s.pending.deadline
			broadcast("B", 2, 12)
			require.Equal(t, id, s.pending.id)
			act("発言")
			broadcast("B", 2, 12)
			require.Nil(t, s.pending)
			broadcast("A", 1, 10)
			require.NotNil(t, s.pending)
			require.NotEqual(t, id, s.pending.id)
			require.Equal(t, deadline, s.pending.deadline)
			act("発言2")
			broadcast("A", 0, 8)
			require.Nil(t, s.pending)
			start(2)
			act("長い発言")
			broadcast("A", 1, 0)
			require.Nil(t, s.pending)
			start(2)
			act(" Over \n")
			broadcast("A", 1, 9)
			require.Nil(t, s.pending)
			start(2)
			act("発言")
			s.receive(packet{Request: kind + "_PHASE_END"})
			broadcast("A", 1, 9)
			require.Nil(t, s.pending)
		})
	}
}

func TestReuseOneTimeInvitation(t *testing.T) {
	m := New("")
	defer m.Close()
	issue := func(reuseID string) InviteResult {
		t.Helper()
		got, err := m.Invite("room", "seat", reuseID, nil, func(bool) bool { return true })
		require.NoError(t, err)
		id, active := m.Status("seat")
		require.Equal(t, got.ID, id)
		require.NotEqual(t, got.Code, id)
		require.False(t, active)
		return got
	}
	first := issue("")
	require.Equal(t, 300, first.ExpiresIn)
	m.invites[first.Code].expires = time.Now().Add(50 * time.Second)
	retry := issue(first.ID)
	require.Equal(t, first.Code, retry.Code)
	require.Equal(t, first.ID, retry.ID)
	require.InDelta(t, 50, retry.ExpiresIn, 1)
	next := issue("")
	require.NotEqual(t, first.Code, next.Code)
	require.NotEqual(t, first.ID, next.ID)
	require.NotContains(t, m.invites, first.Code)
	m.invites[next.Code].expires = time.Now().Add(-time.Second)
	require.NotEqual(t, next.Code, issue(next.ID).Code)
	require.Len(t, m.invites, 1)
	require.Len(t, m.bySeat, 1)
	_, err := m.Invite("room", "other", "", nil, func(resuming bool) bool { return resuming })
	require.ErrorIs(t, err, ErrCode)
	m.Close()
	require.Empty(t, m.invites)
	require.Empty(t, m.bySeat)
}
