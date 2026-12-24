package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDisplayCookieSeesOnlyAnonymousData(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	t.Setenv("BOXDECK_TV_FILMS", t.TempDir())
	a := testApp(t)
	owner := &http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))}
	call := func(path, body string, status int, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, status)
		}
		return w
	}
	call("/api/tv/settings", `{"showTitles":true}`, 200, owner)
	pair := func(root string) *http.Cookie {
		t.Helper()
		var token struct{ Code, Ticket string }
		if err := json.Unmarshal(call(root+"/start", "{}", 200).Body.Bytes(), &token); err != nil {
			t.Fatal(err)
		}
		approval := `{"code":"` + token.Code + `","name":"Private display name"}`
		poll := `{"ticket":"` + token.Ticket + `"}`
		call("/api/tv/approve", approval, 403)
		if root == "/api/tv" {
			call("/api/tv/approve", `{"code":"`+token.Code+`","displayOnly":true}`, 400, owner)
		}
		call("/api/tv/approve", approval, 200, owner)
		call("/api/tv/approve", approval, 400, owner)
		if root == "/tv" && len(call("/api/tv/poll", poll, 200).Result().Cookies()) != 0 {
			t.Fatal("display ticket became a legacy session")
		}
		cookies := call(root+"/poll", poll, 200).Result().Cookies()
		if len(cookies) != 1 || !cookies[0].HttpOnly {
			t.Fatal("missing private cookie")
		}
		if len(call(root+"/poll", poll, 200).Result().Cookies()) != 0 {
			t.Fatal("replayed display ticket")
		}
		return cookies[0]
	}
	old := pair("/api/tv")
	screen := pair("/tv")
	if screen.Path != "/tv" || screen.Name == old.Name {
		t.Fatal("display cookie overlaps the regular TV session")
	}
	stored, err := os.ReadFile(a.tv.path)
	if err != nil || bytes.Contains(stored, []byte(screen.Value)) {
		t.Fatal("display credential persisted in clear text")
	}
	if !strings.Contains(call("/api/mind/live", "", 200, old).Body.String(), "Check search 0") {
		t.Fatal("legacy positive control did not include the title")
	}
	call("/tv/state", "", 401, owner, old)
	mixed := []*http.Cookie{screen, old, owner}
	for _, path := range []string{"/tv/film.json", "/tv/film/v1/home.mp4"} {
		call(path, "", 401, old, owner)
		call(path, "", 404, screen)
	}
	call("/tv/film/v1/other.mp4", "", 403, screen)
	call("/tv/film.json", "{}", 403, screen)
	for _, path := range []string{"/tv", "/tv/", "/tv/tv.js", "/tv/tv.css", "/tv/vendor/geist.woff2", "/tv/vendor/three.js", "/tv/mind-scene.js", "/tv/mind-fibres.js", "/tv/mind-shapes.js", "/tv/mind-light.js", "/tv/mind-cortex.js", "/tv/mind-machines.js", "/tv/mind-machine-data.js", "/tv/map", "/tv/state"} {
		body := call(path, "", 200, mixed...).Body.String()
		for _, private := range []string{"Check search 0", "Tune filters 4", "Private display name", "Atlas", "Orchid", screen.Value, old.Value, owner.Value} {
			if strings.Contains(body, private) {
				t.Fatalf("%s exposed private content", path)
			}
		}
		if path == "/tv/state" || path == "/tv/map" {
			for _, field := range []string{"title", "reason", "label", "model", "folder", "command", "prompt", "ports", "containers", "processes", "topCpu", "topMem", "failedServices", "openUrl"} {
				if strings.Contains(body, `"`+field+`":`) {
					t.Fatalf("%s exposed field %s", path, field)
				}
			}
			var doc map[string]json.RawMessage
			if json.Unmarshal([]byte(body), &doc) != nil {
				t.Fatal("invalid display data")
			}
			if path == "/tv/state" && (!strings.Contains(body, "Codex") || !strings.Contains(body, "Studio") || !strings.Contains(body, `"needsYou":[{`)) {
				t.Fatal("missing safe status")
			}
			if path == "/tv/state" {
				var state struct {
					FilmVersion *string
					Live        struct {
						Agents, NeedsYou []struct {
							ThreadID string
							Place    *int
						}
					}
					Limits []map[string]json.RawMessage
				}
				if err := json.Unmarshal([]byte(body), &state); err != nil || state.FilmVersion == nil || *state.FilmVersion != "" || len(state.Live.NeedsYou) != 1 || len(state.Limits) != 2 {
					t.Fatal("invalid unprovisioned display state")
				}
				places := map[string]int{}
				for _, a := range state.Live.Agents {
					if a.Place == nil || *a.Place < 0 || *a.Place >= 32 {
						t.Fatal("missing agent anchor")
					}
					places[a.ThreadID] = *a.Place
				}
				waiting := state.Live.NeedsYou[0]
				if place, ok := places[waiting.ThreadID]; !ok || waiting.Place == nil || *waiting.Place != place {
					t.Fatal("request and agent positions disagree")
				}
				for _, limit := range state.Limits {
					if len(limit) != 4 || limit["provider"] == nil || limit["resetAt"] == nil || limit["left"] == nil || limit["window"] == nil {
						t.Fatal("limit missing a field or exposing additional information")
					}
				}
			}
			if path == "/tv/map" && (!strings.Contains(body, `"steps":60`) || strings.Contains(body, `"t0"`)) {
				t.Fatal("map lost counts or exposed a raw ID")
			}
		}
	}
	for _, path := range []string{"/api/mind/live", "/", "/login", "/api/health", "/api/tv/devices", "/api/mind", "/api/mind/thread?id=t0", "/api/mind/machines", "/api/mind/machines/local", "/api/ontology", "/api/state", "/api/stream", "/api/limits", "/api/ui/procs", "/api/boxes", "/files/", "/term/", "/mcp", "/cdp", "/tv/state/extra", "/tv/mind-search.js", "/api/jarvis/session"} {
		call(path, "", 403, mixed...)
		call(path, "", 403, screen)
	}
	for _, path := range []string{"/tv/start", "/tv/poll", "/tv/state", "/api/tv/approve", "/api/proc/kill", "/api/mind/cleanup/run", "/api/jarvis/ask"} {
		call(path, "{}", 403, mixed...)
	}
	r := httptest.NewRequest("GET", "/tv/state", nil)
	r.AddCookie(screen)
	if a.authed(r) || a.ownerCookie(r) {
		t.Fatal("display passed an application credential check")
	}
	var list tvSettings
	if err := json.Unmarshal(call("/api/tv/devices", "", 200, owner).Body.Bytes(), &list); err != nil || len(list.Devices) != 2 {
		t.Fatal("missing TV registration")
	}
	call("/api/tv/revoke", `{"id":"`+list.Devices[1].ID+`"}`, 200, owner)
	call("/tv/state", "", 401, mixed...)
	call("/tv/map", "", 401, screen)
}

// The demo has a fixed machine list and disables cleanup, so exercise the
// real sample path and a valid owner session without a legacy TV cookie.
func TestDisplayHidesMachineDetailsAndCannotBorrowCleanup(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	t.Setenv("BOXDECK_TV_FILMS", t.TempDir())
	a := testApp(t)
	a.tv.data.Devices = []tvDevice{{ID: a.sign("display:screen")}}
	a.machines.record("Workshop", true, 8, object{
		"cpu": 12.0, "diskPct": 73.0, "memTotal": 8.0, "memUsed": 2.0,
	}, 2)
	read := func(path string, display bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(&http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))})
		if display {
			r.AddCookie(&http.Cookie{Name: "boxdeck_display", Value: "screen"})
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	const history = "/api/mind/cleanup/history"
	if w := read(history, false); w.Code != http.StatusOK {
		t.Fatalf("owner cannot read cleanup history: %d", w.Code)
	}
	if w := read(history, true); w.Code != http.StatusForbidden {
		t.Fatalf("owner plus display read cleanup history: %d", w.Code)
	}
	w := read("/tv/state", true)
	var state struct{ Machines []object }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil || len(state.Machines) != 1 {
		t.Fatalf("missing display machine summary: %d", w.Code)
	}
	row := state.Machines[0]
	count, exists := row["processCount"]
	if len(row) != 6 || !exists || count != nil || row["name"] != "Workshop" || row["online"] != true ||
		row["cpu"] != 12.0 || row["memory"] != 25.0 || row["disk"] != 73.0 {
		t.Fatal("expected only machine name, availability, three percentages and a nullable process count")
	}
}

func TestDisplayCannotResolveOwnerAlerts(t *testing.T) {
	a := testApp(t)
	a.tv.data.Devices = []tvDevice{{ID: a.sign("display:screen")}}
	alert, _ := a.alerts.raise(Alert{Box: "Studio", Rule: "manual", Title: "Review"})
	resolve := func(display bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/alerts/resolve", strings.NewReader(`{"ids":["`+alert.ID+`"]}`))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))})
		if display {
			r.AddCookie(&http.Cookie{Name: "boxdeck_display", Value: "screen"})
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	if w := resolve(true); w.Code != http.StatusForbidden {
		t.Fatalf("owner plus display resolved an alert: %d", w.Code)
	}
	var counts struct{ Resolved int }
	if w := resolve(false); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &counts) != nil || counts.Resolved != 1 {
		t.Fatal("the owner should still be able to resolve the untouched alert")
	}
}
