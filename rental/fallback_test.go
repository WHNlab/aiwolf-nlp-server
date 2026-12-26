package rental

import (
	"testing"

	"github.com/aiwolfdial/aiwolf-nlp-server/util"
)

func TestTransientFailureKeepsRightToSpeak(t *testing.T) {
	one, zero, limit := 1, 0, 3
	for _, request := range []string{"TALK", "WHISPER"} {
		for _, skip := range []*int{nil, &zero, &one} {
			w, next, _ := failingWorker(t, 400)
			p := packet(request)
			p.Info.RemainSkip = skip
			w.handle(p)
			got := next()
			if got == "Over" || got == "" || skip == &one && got != "Skip" || skip != &one && got == "Skip" {
				t.Errorf("%sの代替応答が不正です: %q", request, got)
			}
		}
	}
	short := fallbackSpeech(speechRules{MaxLength: &limit}, nil)
	if short == "Over" || util.CountLength(short, false, false) > limit {
		t.Errorf("文字数上限に合っていません: %q", short)
	}
}

func TestConsecutiveFailuresEndWithOver(t *testing.T) {
	w, next, calls := failingWorker(t, 400)
	var got []string
	for range maxConsecFailures + 1 {
		w.handle(packet("TALK"))
		got = append(got, next())
	}
	if got[0] == "Over" || got[1] == "Over" || got[2] != "Over" || got[3] != "Over" || *calls != maxConsecFailures {
		t.Fatalf("固定までの応答が不正です: %q calls=%d", got, *calls)
	}
}
