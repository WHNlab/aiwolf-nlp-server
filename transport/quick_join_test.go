package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
	"github.com/aiwolfdial/aiwolf-nlp-server/room"
	"github.com/gin-gonic/gin"
)

func TestQuickJoinAndPerspectiveAPI(t *testing.T) {
	cfg, err := model.LoadFromPath("../config/default_5.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := room.NewManager(*cfg, nil)
	server := &Server{config: *cfg, roomManager: m}
	router := server.buildWebRouter()
	var cookie *http.Cookie
	call := func(path, body string, want int) map[string]any {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if cookies := w.Result().Cookies(); len(cookies) > 0 {
			cookie = cookies[0]
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	presets := call("room-presets", "", 200)["presets"].([]any)
	if len(presets) != 4 {
		t.Fatal(presets)
	}
	for i, n := range []int{5, 7, 9, 13} {
		p := presets[i].(map[string]any)
		if p["agent_count"] != float64(n) || p["is_default"] != (n == 5) {
			t.Fatal(p)
		}
	}
	const quick = "rooms/quick-join"
	const body = `{"name":"主","agent_count":7}`
	for _, bad := range []string{`{}`, `{"name":"主","agent_count":6}`, `{"name":"主","agent_source":"rental","agent_count":7}`, `{"name":"主","agent_source":"other"}`} {
		call(quick, bad, 400)
	}
	created := call(quick, body, 200)
	id := created["room_id"].(string)
	if created["quick_join"].(map[string]any)["result"] != "created" || created["name"] != "主さんの公開ルーム" || created["open_seats"] != float64(6) {
		t.Fatal(created)
	}
	owner := cookie
	for range createRoomLimit + 1 {
		if got := call(quick, body, 200)["quick_join"].(map[string]any)["result"]; got != "already_joined" {
			t.Fatal(got)
		}
	}
	cookie = nil
	joined := call(quick, `{"name":"友人"}`, 200)
	if joined["room_id"] != id || joined["quick_join"].(map[string]any)["result"] != "joined" {
		t.Fatal(joined)
	}
	entry := call("rooms", "", 200)["rooms"].([]any)[0].(map[string]any)
	if entry["host_name"] != "主" || entry["mode"] != "turn" || entry["participants"] != float64(2) || entry["open_seats"] != float64(5) || entry["joinable"] != true || entry["connected"] != float64(0) {
		t.Fatal(entry)
	}
	cookie = nil
	call(quick, `{"name":"別室","agent_count":5}`, 200)
	cookie = nil
	driver := &webBatchRentalDriver{seats: map[*room.Seat]string{}}
	for range room.MaxRentalSlots {
		driver.seats[&room.Seat{}] = "使用中"
	}
	m.SetRentalDriver(driver)
	caps := call("rental-capabilities", "", 200)
	if caps["total_slots"] != float64(3) || caps["full"] != true || caps["available"] != false {
		t.Fatal(caps)
	}
	call(quick, `{"name":"別室","agent_source":"rental"}`, 503)
	path := "rooms/" + id + "/perspective"
	const god = `{"mode":"god"}`
	call("rooms/missing/perspective", god, 404)
	call(path, god, 409)
	call(path, `{"mode":"other"}`, 400)
	r := m.GetRoom(id)
	r.Status = room.StatusRunning
	r.Seats[0].AgentIdx = 1
	r.Seats[0].Role = "VILLAGER"
	call(path, god, 403)
	cookie = owner
	call(path, god, 403)
	r.Seats[0].Alive = false
	for _, mode := range []string{"god", "player"} {
		out := call(path, `{"mode":"`+mode+`"}`, 200)
		if out["viewer"].(map[string]any)["perspective"] != mode || (out["private_agent"].(map[string]any)["god_roles"] != nil) != (mode == "god") {
			t.Fatal(out)
		}
		if call("rooms/"+id, "", 200)["viewer"].(map[string]any)["perspective"] != mode {
			t.Fatal(mode)
		}
	}
}

func TestStaticWebP(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	const file = "img/a.webp"
	(&Server{}).serveStatic(c, fstest.MapFS{file: &fstest.MapFile{Data: []byte("test")}}, file)
	if w.Header().Get("Content-Type") != "image/webp" || w.Body.String() != "test" {
		t.Fatal(w)
	}
}
