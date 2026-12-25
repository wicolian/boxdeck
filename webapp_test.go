package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const fullWebTestGrant = `"orchestration:read","orchestration:operate","settings:write","providers:manage","environment:maintain","preview:operate","diagnostics:read","terminal:read","terminal:operate","source-control:write","filesystem:read","filesystem:write","relay:read","access:read","access:write","relay:write"`

func TestWebSessionIsCheckedPerRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/session" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected credential or path")
			http.Error(w, "invalid", 400)
			return
		}
		permissions := fullWebTestGrant
		switch r.Header.Get("Cookie") {
		case "session=full":
		case "session=partial":
			permissions = strings.TrimSuffix(fullWebTestGrant, `,"relay:write"`)
		case "session=scoped":
			permissions = `"orchestration:read"`
		default:
			fmt.Fprint(w, `{"authenticated":false}`)
			return
		}
		fmt.Fprintf(w, `{"authenticated":true,"sessionMethod":"browser-session-cookie","sessionId":"demo","permissions":[%s]}`, permissions)
	}))
	defer server.Close()
	backend, _ := url.Parse(server.URL)
	origin, _ := url.Parse("https://work.example")
	handler := webHandler(t.TempDir(), origin, backend, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/mind/cleanup/run" || r.URL.Path == "/api/mind/cleanup/auto" {
			if !(&app{}).authed(r) {
				t.Error("missing verified session at the cleanup boundary")
				http.Error(w, "denied", 403)
				return
			}
			w.WriteHeader(204)
			return
		}
		if r.URL.Path == "/api/proc/kill" {
			w.WriteHeader(202)
			return
		}
		if r.URL.Path != "/api/boxes" || r.Header.Get("Cookie") != "" || !(&app{}).authed(r) {
			t.Error("invalid identity at the deck boundary")
		}
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		cookie, path string
		want         int
	}{{"", "boxes", 401}, {"session=scoped", "boxes", 403}, {"session=full", "boxes", 204}, {"session=revoked", "boxes", 401}, {"session=full", "files", 404}} {
		r := httptest.NewRequest("GET", "/boxdeck/api/"+tc.path, nil)
		r.Host = origin.Host
		r.Header.Set("Cookie", tc.cookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want || len(w.Result().Cookies()) > 0 {
			t.Errorf("%s, %s: status %d, want %d without issuing a cookie", tc.cookie, tc.path, w.Code, tc.want)
		}
	}
	for _, tc := range []struct {
		cookie, authorization, method, path, demo string
		want                                      int
	}{
		{"session=partial", "", "POST", "mind/cleanup/run", "", 403},
		{"", "Bearer example", "POST", "mind/cleanup/run", "", 403},
		{"boxdeck_tv=example", "", "POST", "mind/cleanup/run", "", 401},
		{"", "T3-Session demo", "POST", "mind/cleanup/run", "", 403},
		{"session=full", "", "POST", "mind/cleanup/run", "", 204},
		{"session=full", "", "PUT", "mind/cleanup/auto", "", 204},
		{"session=full", "", "PUT", "mind/cleanup/run", "", 404},
		{"session=full", "", "PUT", "mind/cleanup/auto", "1", 403},
		{"session=full", "", "POST", "mind/cleanup/run", "1", 403},
		{"session=full", "", "POST", "tv/approve", "", 404},
	} {
		t.Setenv("BOXDECK_DEMO", tc.demo)
		r := httptest.NewRequest(tc.method, "/boxdeck/api/"+tc.path, strings.NewReader("{}"))
		r.Host = origin.Host
		r.Header.Set("Origin", origin.String())
		r.Header.Set("Cookie", tc.cookie)
		r.Header.Set("Authorization", tc.authorization)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s with %s %s, demo %s: got %d, want %d", tc.method, tc.path, tc.cookie, tc.authorization, tc.demo, w.Code, tc.want)
		}
		if tc.authorization == "T3-Session demo" && (&app{}).authed(r) {
			t.Error("a session label authorized a direct request")
		}
	}
	t.Setenv("BOXDECK_DEMO", "")
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"pid":23}`, 400},
		{`{"pid":1,"startTicks":456}`, 400},
		{`{"pid":23,"startTicks":456,"machine":"other"}`, 400},
		{`{"pid":23,"signal":"SIGTERM","startTicks":456}`, 202},
	} {
		r := httptest.NewRequest("POST", "/boxdeck/api/proc/kill", strings.NewReader(tc.body))
		r.Host = origin.Host
		r.Header.Set("Cookie", "session=full")
		r.Header.Set("Origin", origin.String())
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("Stop %s returned %d, want %d", tc.body, w.Code, tc.want)
		}
	}

}

func TestWebProxyPinsOriginAndForwarding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "work.example" || r.Header.Get("X-Forwarded-Host") != "work.example" || r.Header.Get("X-Forwarded-For") != "192.0.2.1" || r.Header.Get("X-Forwarded-Proto") != "https" || r.Header.Get("Forwarded") != "" || r.Header.Get("Tailscale-User-Login") != "" {
			t.Error("untrusted forwarding metadata reached server")
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	origin, _ := url.Parse("https://work.example")
	backend, _ := url.Parse(server.URL)
	handler := webHandler(t.TempDir(), origin, backend, http.NotFoundHandler())
	for _, tc := range []struct {
		host, origin, path, method string
		want                       int
	}{
		{"work.example", "https://work.example", "/api/auth/browser-session", "POST", 204},
		{"work.example", "http://work.example", "/api/auth/browser-session", "POST", 403},
		{"wrong.example", "", "/api/auth/session", "GET", 421},
		{"work.example", "https://wrong.example", "/ws", "GET", 403},
		{"work.example", "", "/ws", "GET", 403},
		{"work.example", "", "/boxdeck/api/jarvis/confirm", "POST", 403},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = tc.host
		if tc.path == "/ws" {
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Connection", "Upgrade")
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		for _, key := range []string{"X-Forwarded-For", "Forwarded", "X-Forwarded-Host", "X-Forwarded-Proto", "Tailscale-User-Login"} {
			r.Header.Set(key, "untrusted")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s, %s: status %d, want %d", tc.origin, tc.path, w.Code, tc.want)
		}
	}
}

func TestWebOwnerBoundaries(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("session")
		if r.URL.Path != "/api/auth/session" || err != nil || (c.Value != "one" && c.Value != "two") {
			t.Error("unexpected upstream request")
			http.Error(w, "invalid", 400)
			return
		}
		fmt.Fprintf(w, `{"authenticated":true,"sessionMethod":"browser-session-cookie","sessionId":%q,"permissions":[%s]}`, c.Value, fullWebTestGrant)
	}))
	defer server.Close()
	backend, _ := url.Parse(server.URL)
	origin, _ := url.Parse("https://work.example")
	a := cleanupFixture(t)
	a.tv.data.Devices = []tvDevice{{ID: a.sign("display:screen")}}
	handler := webHandler(t.TempDir(), origin, backend, a)
	call := func(t *testing.T, method, path, cookies, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = origin.Host
		r.Header.Set("Cookie", cookies)
		r.Header.Set("Origin", origin.String())
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
		return w
	}

	t.Run("display stays on its own routes", func(t *testing.T) {
		const mixed = "session=one; boxdeck_display=screen"
		call(t, "GET", "/tv/state", mixed, "", 200)
		call(t, "GET", "/tv/state", "session=one", "", 401)
		call(t, "GET", "/api/auth/session", mixed, "", 403)
		call(t, "GET", "/boxdeck/api/mind/reviews", "session=one", "", 200)
		call(t, "GET", "/boxdeck/api/mind/reviews", mixed, "", 403)
		call(t, "GET", "/boxdeck/api/mind/reviews", "session=one; boxdeck_tv=screen", "", 401)
		call(t, "POST", "/boxdeck/api/mind/cleanup/run", mixed, "{}", 403)
	})
	t.Run("unknown routes stop before authentication", func(t *testing.T) {
		call(t, "GET", "/boxdeck/api/mind/reviews/order", "", "", 404)
		call(t, "POST", "/boxdeck/api/mind/reviews/invalid/skip", "", "{}", 404)
		call(t, "GET", "/boxdeck/api/jarvis/say/a/b", "", "", 404)
		call(t, "POST", "/boxdeck/api/apps/a/b/start", "", "{}", 404)
	})
	t.Run("voice identity", func(t *testing.T) {
		call(t, "GET", "/boxdeck/api/jarvis/devices", "session=one", "", 200)
	})
	t.Run("cleanup preview is scoped to the issuing session", func(t *testing.T) {
		const root = "/boxdeck/api/mind/cleanup/"
		w := call(t, "GET", root+"preview", "session=one", "", 200)
		var preview cleanupPreview
		if json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.ID == "" {
			t.Fatal("missing cleanup preview")
		}
		body := fmt.Sprintf(`{"previewId":%q,"itemIds":[]}`, preview.ID)
		call(t, "POST", root+"run", "session=two", body, 409)
		// Only the issuing session may get as far as validating an empty selection.
		call(t, "POST", root+"run", "session=one", body, 400)
	})
}
