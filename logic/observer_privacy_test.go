package logic

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

type privateMessageObserver struct {
	trackingObserver
	payloads []string
}

func (o *privateMessageObserver) OnRequest(_ string, _ model.AgentView, b json.RawMessage) {
	o.payloads = append(o.payloads, string(b))
}

func (o *privateMessageObserver) OnResponse(_ string, _ model.AgentView, text string, _ error) {
	o.payloads = append(o.payloads, text)
}

func TestOwnerMessagesBypassGeneralLogs(t *testing.T) {
	srv, conns := newWSServer(t)
	agent, client := newTestAgent(t, srv, conns, 1, "a1", model.R_VILLAGER, nil)
	agent.OwnerInbox = model.NewOwnerInbox()
	agent.OwnerInbox.Push("本人だけの助言")
	agent.KeyPhrase = "席の秘密"
	agent.ViewerURL = "https://example.org/#/rooms/PRIVATE"
	obs := &privateMessageObserver{}
	g := newTestGame([]*model.Agent{agent}, nil, nil, obs)
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(previous)

	_, err := g.requestToAgent(agent, model.R_INITIALIZE)
	require.NoError(t, err)
	_, packet, err := client.ReadMessage()
	require.NoError(t, err)
	for _, value := range []string{"本人だけの助言", agent.KeyPhrase, agent.ViewerURL} {
		require.Contains(t, string(packet), value)
	}
	go func() {
		if _, _, err := client.ReadMessage(); err == nil {
			_ = client.WriteMessage(websocket.TextMessage, []byte(`{"response":"公開の発言","note":"本人だけの返信","expression":"smile"}`))
		}
	}()
	text, mood, err := g.requestWithExpression(agent, model.R_TALK)
	require.NoError(t, err)
	require.Equal(t, "公開の発言", text)
	require.Equal(t, "smile", mood)
	require.Equal(t, []string{"本人だけの返信"}, obs.sortedOwnerMessages())
	require.Len(t, obs.payloads, 4)
	require.Contains(t, obs.payloads[0], "INITIALIZE")
	require.Equal(t, text, obs.payloads[3])
	for _, raw := range append(obs.payloads, log.String()) {
		for _, secret := range []string{"本人だけの助言", "本人だけの返信", agent.KeyPhrase, agent.ViewerURL} {
			require.NotContains(t, raw, secret)
		}
	}
}
