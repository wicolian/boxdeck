package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Exercise the identity boundary itself, even when a caller bypasses the
// normal HTTP dispatcher as an internal stream handler can.
func TestDisplayCannotBorrowJarvisIdentity(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	r := httptest.NewRequest("GET", "/api/jarvis/devices", nil)
	r.AddCookie(&http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))})
	if a.jarvisSession(r) == "" {
		t.Fatal("owner has no voice session")
	}
	r.AddCookie(&http.Cookie{Name: displayCookie, Value: "unpaired"})
	if a.jarvisSession(r) != "" {
		t.Error("display borrowed an owner's speech identity")
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("devices returned %d to a display", w.Code)
	}
}

func TestDisplayCannotBorrowReviewAccess(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	a.cfg.ReadOnlyTokens = []string{"bdr_screen"}
	r := httptest.NewRequest("GET", reviewsPath, nil)
	r.Header.Set("Authorization", "Bearer bdr_screen")
	w := httptest.NewRecorder()
	if !a.serveReviews(w, r) || w.Code != 200 {
		t.Fatal("read-only count unavailable")
	}
	r.AddCookie(&http.Cookie{Name: displayCookie, Value: "unpaired"})
	w = httptest.NewRecorder()
	if !a.serveReviews(w, r) || w.Code != 403 {
		t.Error("display reached the review count through the route handler")
	}
	for _, path := range []string{"", "/sample-101", "/sample-101/approve", "/order"} {
		method := "GET"
		if path == "/sample-101/approve" || path == "/order" {
			method = "POST"
		}
		req := httptest.NewRequest(method, reviewsPath+path, nil)
		req.AddCookie(&http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))})
		req.AddCookie(&http.Cookie{Name: displayCookie, Value: "unpaired"})
		rec := httptest.NewRecorder()
		a.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("display reached %q: %d", path, rec.Code)
		}
	}
}

func TestReviewBearerCannotReadPrivateRowsOrChangeQueue(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.app.cfg.Tokens = []string{"bd_full"}
	for _, tc := range []struct{ path, body string }{
		{"", ""}, {"/sample-1", ""}, {"/sample-1/skip", "{}"}, {"/sample-1/resume", "{}"}, {"/sample-1/next", "{}"}, {"/order", `{"ids":["sample-1"]}`}, {"/sample-1/approve", "{}"},
	} {
		w := h.request(tc.path, tc.body, "bd_full")
		if w.Code != 403 {
			t.Errorf("full bearer reached %q: %d", tc.path, w.Code)
		}
	}
	if h.reads != 0 || len(h.posts) != 0 {
		t.Error("denied bearer reached GitHub")
	}
	if h.request("", "", "unknown").Code != 401 {
		t.Error("unknown review credential was not rejected")
	}
	if h.request("", "", "cross").Code != 403 {
		t.Error("cross-site review read accepted")
	}
	for _, path := range []string{"/api/jarvis/ask", "/api/jarvis/devices"} {
		if bearerRequest(h.app, "GET", path, "unknown", "").Code != 401 {
			t.Errorf("%s accepted unknown credential", path)
		}
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Origin", "https://elsewhere.invalid")
		r.AddCookie(&http.Cookie{Name: "boxdeck", Value: h.app.cookieValue(time.Now().Add(time.Hour))})
		w := httptest.NewRecorder()
		h.app.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Error("cross-site voice access accepted")
		}
	}
}

func TestInvalidCredentialsCannotFallBackToOwner(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	for _, path := range []string{reviewsPath, "/api/jarvis/devices"} {
		for _, header := range []string{"Bearer unknown", "Bearer", "Basic invalid", "Unknown scheme"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Authorization", header)
			r.AddCookie(&http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))})
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if w.Code != 401 {
				t.Errorf("%s returned %d for invalid credentials with an owner cookie", path, w.Code)
			}
		}
	}
}

func TestVoicePublishesOnlyTheConfiguredHTTPSOrigin(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	for _, check := range []struct{ origin, want string }{
		{"https://secure.example:8443/", "https://secure.example:8443"},
		{"http://secure.example", ""},
		{"https://user@secure.example", ""},
		{"https://secure.example/path", ""},
		{"https://secure.example/?key=unwanted", ""},
	} {
		a.cfg.Jarvis.HTTPSURL = check.origin
		w := request(a, "GET", "/api/jarvis/devices", true)
		var response struct {
			HTTPSURL string `json:"httpsUrl"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.HTTPSURL != check.want {
			t.Fatal("unexpected microphone link")
		}
	}
}

func TestReviewRequesterIsDistinctFromTheAuthor(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.prs["1"]["timelineItems"] = object{"nodes": []object{
		{"requestedReviewer": object{"login": "owner"}, "actor": object{"login": "requester"}, "createdAt": "2026-01-01T03:00:00Z"},
		{"requestedReviewer": object{"login": "different"}, "actor": object{"login": "unrelated"}, "createdAt": "2026-01-01T03:01:00Z"},
	}}
	list := h.list()
	if len(list.Reviews) != 1 {
		t.Fatal("missing request")
	}
	row := list.Reviews[0]
	if row.RequestedBy == nil || *row.RequestedBy != "requester" || row.Author == nil || *row.Author != "author" {
		t.Fatal("review requester confused with another actor or author")
	}
}
