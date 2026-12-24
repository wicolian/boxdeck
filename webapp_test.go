package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWebSessionIsCheckedPerRequest(t *testing.T) {
	const grant = `"orchestration:read","orchestration:operate","settings:write","providers:manage","environment:maintain","preview:operate","diagnostics:read","terminal:read","terminal:operate","source-control:write","filesystem:read","filesystem:write","relay:read","access:read","access:write","relay:write"`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/session" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected credential or path")
			http.Error(w, "invalid", 400)
			return
		}
		permissions := grant
		switch r.Header.Get("Cookie") {
		case "session=full":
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
