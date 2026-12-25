package rental

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/room"
)

type fakeTransport func(body string) string

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f(string(body))))}, nil
}

const speechResponse = `{"status":"completed","output_text":"{\"speech\":\"Over\",\"note\":\"\"}"}`

func newTestWorker(t *testing.T, api fakeTransport) *worker {
	t.Helper()
	t.Setenv("AIWOLF_RENTAL_DAILY_USD", "1")
	t.Setenv("AIWOLF_RENTAL_MATCH_USD", "1")
	client := newOpenAIClient("test")
	client.http.Transport = api
	m := &Manager{client: client, budget: NewBudgetInMemory(), workers: map[*room.Seat]*worker{}}
	seat := &room.Seat{}
	w := newWorker(m, &room.Room{ID: "room"}, seat, "テスト", "", "token", nil)
	t.Cleanup(w.cancel)
	return w
}

func packet(request string, advice ...string) *packetIn {
	return &packetIn{Request: request, Info: &infoIn{OwnerMessages: advice}}
}

func TestAdviceSurvivesNonActionPacketsAndAPIFailure(t *testing.T) {
	var bodies []string
	fail := true
	w := newTestWorker(t, func(body string) string {
		bodies = append(bodies, body)
		if fail {
			return "壊れた応答"
		}
		return speechResponse
	})
	w.handle(packet("DAILY_INITIALIZE", "朝の助言"))
	w.handle(packet("DAILY_FINISH", "夜の助言"))
	w.handle(packet("TALK"))
	fail = false
	w.handle(packet("TALK"))
	w.handle(packet("TALK"))
	if len(bodies) != 3 {
		t.Fatalf("呼び出し回数が不正です: %d", len(bodies))
	}
	for i, want := range []bool{true, true, false} {
		for _, advice := range []string{"朝の助言", "夜の助言"} {
			if strings.Contains(bodies[i], advice) != want {
				t.Errorf("%d回目の%sの有無が不正です", i+1, advice)
			}
		}
	}
}

func TestAdviceReceivedDuringGenerationIsKept(t *testing.T) {
	var w *worker
	w = newTestWorker(t, func(string) string {
		w.mu.Lock()
		w.addAdviceLocked("生成中の助言")
		w.mu.Unlock()
		return speechResponse
	})
	w.handle(packet("TALK", "先の助言"))
	if len(w.advice) != 1 || w.advice[0].text != "生成中の助言" {
		t.Fatalf("生成中の助言が失われました: %v", w.advice)
	}
}

func TestPendingAdviceAndPromptStayWithinLimits(t *testing.T) {
	w := newTestWorker(t, nil)
	for range 200 {
		w.handle(packet("DAILY_FINISH", strings.Repeat("あ", 1000)))
	}
	runes := 0
	for _, a := range w.advice {
		runes += len([]rune(a.text))
	}
	if len(w.advice) > maxPendingAdvice || runes > maxPendingAdviceRunes {
		t.Fatalf("未処理の助言が上限を超えています: %d件 %d文字", len(w.advice), runes)
	}
	long := strings.Repeat("長", 3000)
	for range maxHistoryLines {
		w.talks = append(w.talks, talkIn{Text: long})
		w.whispers = append(w.whispers, talkIn{Text: long})
	}
	input, sent, err := buildPrompt(w, "TALK")
	if err != nil {
		t.Fatal(err)
	}
	var in promptInput
	if err := json.Unmarshal([]byte(input[1].Content), &in); err != nil {
		t.Fatal(err)
	}
	if len(input[1].Content) > maxPromptBytes || len(in.OwnerAdvice) == 0 || sent.to != w.adviceSeq {
		t.Fatalf("入力の削減が不正です: %d bytes advice=%d", len(input[1].Content), len(in.OwnerAdvice))
	}
}

func TestOversizedPromptIsNotSent(t *testing.T) {
	called := false
	w := newTestWorker(t, func(string) string { called = true; return speechResponse })
	p := packet("TALK", "助言")
	p.Info.StatusMap = map[string]string{strings.Repeat("x", maxPromptBytes): "ALIVE"}
	w.handle(p)
	if called || w.calls != 0 || len(w.advice) != 1 {
		t.Fatalf("上限超過の入力を送信しました: called=%v calls=%d", called, w.calls)
	}
}

func TestReservationFollowsInputSize(t *testing.T) {
	var w *worker
	var reserved []float64
	w = newTestWorker(t, func(body string) string {
		w.mgr.budget.mu.Lock()
		reserved = append(reserved, w.mgr.budget.spent)
		w.mgr.budget.mu.Unlock()
		// 計算式の誤りを見逃さないよう、期待値は estimateCost を使わずに求める。
		want := float64(len(body))*costPerInputToken + maxOutputTokens*costPerOutputToken
		if got := reserved[len(reserved)-1]; got < want {
			t.Errorf("予約額が入力サイズに足りません: %v < %v", got, want)
		}
		return speechResponse
	})
	w.handle(packet("TALK", strings.Repeat("あ", 1000)))
	if len(reserved) != 1 {
		t.Fatal("呼び出されませんでした")
	}
	// 予約額が残予算を超える呼び出しは送信前に拒否する。
	w.mgr.budget.matchCap = w.mgr.budget.spent + 0.001
	w.handle(packet("TALK"))
	if len(reserved) != 1 {
		t.Fatal("上限を超える呼び出しを送信しました")
	}
}
