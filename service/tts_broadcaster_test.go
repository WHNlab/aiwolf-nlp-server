package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type fakeVoicevox struct {
	mu    sync.Mutex
	texts []string
}

func (f *fakeVoicevox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/audio_query" {
		f.mu.Lock()
		f.texts = append(f.texts, r.URL.Query().Get("text"))
		f.mu.Unlock()
	}
	w.Write([]byte("{}"))
}

func (f *fakeVoicevox) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.texts)
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func newTestTTS(t *testing.T, handler http.Handler, ffmpeg string, timeout time.Duration) *TTSBroadcaster {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	var config model.Config
	config.TTSBroadcaster = model.TTSBroadcasterConfig{
		Host:           server.URL,
		Timeout:        timeout,
		SegmentDir:     t.TempDir(),
		TempDir:        t.TempDir(),
		TargetDuration: time.Second,
		FfmpegPath:     writeScript(t, ffmpeg),
		// 再生時間が長くても、ゲーム側が待たされないことを確かめる値。
		FfprobePath: writeScript(t, "echo 0.9"),
	}
	tts := NewTTSBroadcaster(config)
	tts.retention = func(time.Duration) time.Duration { return time.Hour }
	t.Cleanup(tts.Close)
	return tts
}

const fakeFfmpeg = `for last; do :; done; : > "$last"`

func waitDone(t *testing.T, stream *Stream) {
	t.Helper()
	select {
	case <-stream.finalized:
	case <-time.After(30 * time.Second):
		t.Fatal("ワーカーが終了しません")
	}
}

func talk(text string) model.TalkView {
	return model.TalkView{Text: text}
}

// #20
func TestTTSSkipsWhisper(t *testing.T) {
	voicevox := &fakeVoicevox{}
	tts := newTestTTS(t, voicevox, fakeFfmpeg, 5*time.Second)
	o := tts.AsObserver()
	voice := 1

	o.OnGameStart("g", nil, model.GameState{})
	stream := tts.getStream("g")
	o.OnTalk("g", 1, model.R_WHISPER, talk("secret"), &voice, model.GameState{})
	o.OnTalk("g", 1, model.R_TALK, talk("public"), &voice, model.GameState{})
	o.OnGameEnd("g", model.T_NONE, model.GameState{})
	waitDone(t, stream)

	want := []string{"ゲームが開始されました", "public", "ゲームが終了しました"}
	if got := voicevox.received(); !slices.Equal(got, want) {
		t.Errorf("音声化した発言が不正です: %q", got)
	}
}

// #21
func TestTTSDoesNotBlockGameAndKeepsOrder(t *testing.T) {
	voicevox := &fakeVoicevox{}
	tts := newTestTTS(t, voicevox, fakeFfmpeg, 5*time.Second)
	tts.CreateStream("g")
	stream := tts.getStream("g")

	var want []string
	started := time.Now()
	for i := range 20 {
		text := strings.Repeat("a", i+1)
		want = append(want, text)
		tts.BroadcastText("g", text, 1)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("ゲーム側が待たされています: %s", elapsed)
	}
	tts.CloseStream("g")
	tts.CloseStream("g")
	tts.BroadcastText("g", "終了後", 1)
	waitDone(t, stream)

	if got := voicevox.received(); !slices.Equal(got, want) {
		t.Errorf("発言順が不正です: %q", got)
	}
	playlist, err := os.ReadFile(filepath.Join(tts.getSegmentDir("g"), playlistFile))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(playlist), ".ts"); got != len(want) {
		t.Errorf("セグメント数が不正です: %d", got)
	}
}

// #21
func TestTTSHungFfmpegIsAbandoned(t *testing.T) {
	tts := newTestTTS(t, &fakeVoicevox{}, "sleep 30 & sleep 30", 300*time.Millisecond)
	tts.CreateStream("g")
	stream := tts.getStream("g")

	started := time.Now()
	tts.BroadcastText("g", "hello", 1)
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Errorf("ゲーム側が待たされています: %s", elapsed)
	}
	tts.CloseStream("g")
	waitDone(t, stream)
}

// #21
func TestTTSDropsWhenQueueIsFull(t *testing.T) {
	release := make(chan struct{})
	voicevox := &fakeVoicevox{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		voicevox.ServeHTTP(w, r)
	})
	tts := newTestTTS(t, handler, fakeFfmpeg, 10*time.Second)
	tts.CreateStream("g")
	stream := tts.getStream("g")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ttsQueueSize + 10 {
			tts.BroadcastText("g", "a", 1)
		}
		tts.CloseStream("g")
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("満杯の待ち行列で停止しました")
	}
	if got := len(stream.queue); got > ttsQueueSize {
		t.Errorf("上限を超えています: %d", got)
	}
	close(release)
	waitDone(t, stream)
}

// #50
func TestTTSPlaylistIsTerminatedAndKeptForViewers(t *testing.T) {
	tts := newTestTTS(t, &fakeVoicevox{}, fakeFfmpeg, 5*time.Second)
	tts.CreateStream("g")
	stream := tts.getStream("g")
	tts.BroadcastText("g", "a", 1)
	tts.CloseStream("g")
	waitDone(t, stream)

	playlist, err := os.ReadFile(filepath.Join(tts.getSegmentDir("g"), playlistFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(playlist), "#EXT-X-ENDLIST\n") || strings.Count(string(playlist), ".ts") != 1 {
		t.Errorf("終端が不正です: %s", playlist)
	}
	if tts.getStream("g") == nil {
		t.Error("猶予中にストリームが解放されています")
	}

	tts.Close()
	select {
	case <-stream.done:
	default:
		t.Error("停止後もワーカーが残っています")
	}
}

// #49
func TestTTSReleasesStreamAfterRetention(t *testing.T) {
	tts := newTestTTS(t, &fakeVoicevox{}, fakeFfmpeg, 5*time.Second)
	tts.retention = func(time.Duration) time.Duration { return 0 }
	tts.CreateStream("g")
	stream := tts.getStream("g")
	tts.BroadcastText("g", "a", 1)
	tts.CloseStream("g")
	select {
	case <-stream.done:
	case <-time.After(30 * time.Second):
		t.Fatal("ワーカーが終了しません")
	}

	if tts.getStream("g") != nil {
		t.Error("終了したストリームが残っています")
	}
	if _, err := os.Stat(tts.getSegmentDir("g")); !os.IsNotExist(err) {
		t.Errorf("セグメントが残っています: %v", err)
	}
}
