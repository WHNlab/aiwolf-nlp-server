package agentsession

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInviteExpiry(t *testing.T) {
	m := New("")
	issue := func() string { return m.Invite("room", "seat", nil, func() bool { return true }) }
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
