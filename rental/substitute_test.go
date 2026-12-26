package rental

import (
	"strings"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/stretchr/testify/require"
)

func TestSubstituteUsesRentalBudgetAndCapacity(t *testing.T) {
	var bodies []string
	m := newTestWorker(t, func(body string) string {
		bodies = append(bodies, body)
		return `{"status":"completed","output_text":"{\"target\":\"自分\",\"note\":\"非公開\"}"}`
	}).mgr
	defer m.Close()
	r := &room.Room{ID: "代打"}
	main := &room.Seat{GameName: "自分"}
	act := m.AcquireSubstitute(r, main)
	require.NotNil(t, act)
	require.Nil(t, m.AcquireSubstitute(r, main))
	require.Equal(t, 2, m.AvailableSlots())
	require.NotNil(t, m.AcquireSubstitute(r, &room.Seat{}))
	require.NotNil(t, m.AcquireSubstitute(r, &room.Seat{}))
	require.Nil(t, m.AcquireSubstitute(r, &room.Seat{}))
	require.ErrorIs(t, m.Attach(r, &room.Seat{}, "", "", nil), ErrNoWorkers)
	require.Empty(t, act([]byte(`{"request":"FINISH"}`)))
	require.Empty(t, bodies)
	packet := []byte(`{"request":"ATTACK","setting":{"timeout":{"action":8000}},"info":{"agent":"自分","day":1,"role_map":{"自分":"WEREWOLF","仲間":"WEREWOLF"},"status_map":{"自分":"ALIVE","候補":"ALIVE","仲間":"ALIVE","死亡":"DEAD"}},"talk_history":[{"day":1,"agent":"候補","text":"この発言は一度だけ"}]}`)
	require.Equal(t, "候補", act(packet))
	require.Equal(t, "候補", act(packet))
	require.Len(t, bodies, 2)
	require.Equal(t, 1, strings.Count(bodies[1], "この発言は一度だけ"))
	require.Positive(t, m.budget.spent)
	require.Positive(t, m.budget.matches[r.ID])
	m.budget.matchCap = m.budget.matches[r.ID]
	require.Equal(t, "候補", act(packet))
	require.Len(t, bodies, 2)
	m.Detach(main)
	m.EndMatch(r.ID)
	require.NotContains(t, m.budget.matches, r.ID)
	require.Equal(t, 1, m.AvailableSlots())
	require.Empty(t, act(packet))
	m.Close()
	require.Nil(t, m.AcquireSubstitute(r, &room.Seat{}))
}

func TestSubstituteWithoutProvider(t *testing.T) {
	m := &Manager{workers: map[*room.Seat]*worker{}, budget: NewBudgetInMemory()}
	require.Nil(t, m.AcquireSubstitute(&room.Room{}, &room.Seat{}))
}

func TestExpressionOnlyOnPublicRentalSpeech(t *testing.T) {
	talk := schemaFor("TALK", nil)
	out := parseOutput(`{"speech":"そうですね","expression":"smile","note":"メモ"}`, talk)
	require.NotNil(t, out)
	require.Equal(t, "smile", out.expression)
	require.Nil(t, parseOutput(`{"speech":"そうですね","expression":"smile","note":"メモ"}`, schemaFor("WHISPER", nil)))
	require.Nil(t, parseOutput(`{"speech":"そうですね","expression":"invalid","note":"メモ"}`, talk))
	require.Nil(t, parseOutput(`{"target":"候補","expression":"smile","note":"メモ"}`, schemaFor("VOTE", []string{"候補"})))
	w := newTestWorker(t, func(body string) string {
		require.Contains(t, body, `"expression"`)
		return `{"status":"completed","output_text":"{\"speech\":\"そうですね\",\"note\":\"メモ\",\"expression\":\"think\"}"}`
	})
	w.observe(packet("TALK"))
	decision := w.decide("TALK")
	require.JSONEq(t, `{"response":"そうですね","note":"メモ","expression":"think"}`, decision.encode())
}
