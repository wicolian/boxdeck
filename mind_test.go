package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTVPairingAndVisibility(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	owner := &http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Now().Add(time.Hour))}
	call := func(cookie *http.Cookie, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s returned %d, want %d", path, w.Code, want)
		}
		return w
	}
	var start struct {
		Code, Ticket string
		ExpiresAt    int64
	}
	w := call(nil, "/api/tv/start", "{}", 200)
	if json.Unmarshal(w.Body.Bytes(), &start) != nil || len(start.Code) != 6 || start.Ticket == "" || time.Until(time.UnixMilli(start.ExpiresAt)) > 5*time.Minute {
		t.Fatal("invalid code, ticket or expiry")
	}
	approve := `{"code":"` + start.Code + `"}`
	poll := `{"ticket":"` + start.Ticket + `"}`
	call(nil, "/api/tv/approve", approve, 403)
	if !strings.Contains(call(nil, "/api/tv/poll", poll, 200).Body.String(), "pending") {
		t.Fatal("approved without owner")
	}
	call(owner, "/api/tv/approve", approve, 200)
	cookies := call(nil, "/api/tv/poll", poll, 200).Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly {
		t.Fatal("missing private cookie")
	}
	tv := cookies[0]
	if len(call(nil, "/api/tv/poll", poll, 200).Result().Cookies()) != 0 {
		t.Fatal("ticket replayed")
	}
	for _, path := range []string{"/api/mind/thread?id=t0", "/api/ontology/object?id=thread:t0", "/api/ontology/search?q=Check", "/api/files", "/files/", "/term/", "/mcp", "/api/tv/devices", "/api/state"} {
		call(tv, path, "", 403)
	}
	call(tv, "/api/tv/settings", `{"showTitles":true}`, 403)
	both := httptest.NewRequest("GET", "/api/state", nil)
	both.AddCookie(tv)
	both.AddCookie(owner)
	bothReply := httptest.NewRecorder()
	a.ServeHTTP(bothReply, both)
	if bothReply.Code != 200 {
		t.Fatalf("signed-in owner lost access after pairing the same browser: %d", bothReply.Code)
	}
	const title = "Check search 0"
	a.cfg.ReadOnlyTokens = []string{"bdr_fixture"}
	for _, path := range []string{"/api/mind", "/api/mind/live"} {
		if !strings.Contains(call(owner, path, "", 200).Body.String(), title) {
			t.Fatal("missing positive control")
		}
		for _, w := range []*httptest.ResponseRecorder{call(tv, path, "", 200), bearerRequest(a, "GET", path, "bdr_fixture", "")} {
			if strings.Contains(w.Body.String(), title) || !strings.Contains(w.Body.String(), `"titlesHidden":true`) || strings.Contains(w.Body.String(), "Tune filters") {
				t.Fatalf("unredacted %s", path)
			}
		}
	}
	srv := httptest.NewServer(a)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/api/stream", nil)
	req.AddCookie(tv)
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(res.Body)
	event, _ := reader.ReadString('\n')
	data, _ := reader.ReadString('\n')
	res.Body.Close()
	if event != "event: mind\n" || strings.Contains(data, title) || !strings.Contains(data, `"titlesHidden":true`) {
		t.Fatal("TV stream exposed private data or missed Mind")
	}
	call(owner, "/api/tv/settings", `{"showTitles":true}`, 200)
	if !strings.Contains(call(tv, "/api/mind/live", "", 200).Body.String(), title) {
		t.Fatal("owner switch ignored")
	}
	var list tvSettings
	if json.Unmarshal(call(owner, "/api/tv/devices", "", 200).Body.Bytes(), &list) != nil || len(list.Devices) != 1 {
		t.Fatal("missing TV")
	}
	call(owner, "/api/tv/revoke", `{"id":"`+list.Devices[0].ID+`"}`, 200)
	call(tv, "/api/mind/live", "", 401)
	for range 5 {
		call(nil, "/api/tv/start", "{}", 200)
	}
	call(nil, "/api/tv/start", "{}", 429)
	for range 9 {
		call(owner, "/api/tv/approve", `{"code":"!"}`, 400)
	}
	call(owner, "/api/tv/approve", `{"code":"!"}`, 429)
}

func TestMindUnknownLayoutReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("create table other(id integer)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	t.Setenv("BOXDECK_DEMO", "0")
	m := newMind(config{T3Path: path})
	defer m.db.Close()
	if _, err = m.db.Exec("create table unexpected(id integer)"); err == nil {
		t.Fatal("reader allowed a write")
	}
	if _, _, err = readIndex(t.Context(), m.db, mindIndex{}); err == nil {
		t.Fatal("accepted unknown layout")
	}
	m.updateLive(t.Context())
	if m.liveData(false)["stale"] != true || m.snapshot.Load().source != "none" {
		t.Fatal("reported unknown layout as live")
	}
}

func TestMindActiveRequiresInputAndOmitsCommand(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE orchestration_v2_projection_threads(thread_id,title,project_id,payload_json,deleted_at);
 CREATE TABLE orchestration_v2_projection_runs(thread_id,run_id,status,provider_instance_id,provider,payload_json,requested_at);
 CREATE TABLE orchestration_v2_projection_runtime_requests(thread_id,status,created_at);
 CREATE TABLE orchestration_v2_projection_turn_items(thread_id,run_id,turn_item_id,type,status,ordinal,payload_json,updated_at);
 INSERT INTO orchestration_v2_projection_threads VALUES ('t','Example','p','{}',NULL);
 INSERT INTO orchestration_v2_projection_runs VALUES ('t','r','waiting','a','codex','{}','2026-01-01T00:00:00Z');
 INSERT INTO orchestration_v2_projection_turn_items VALUES ('t','r','step','command_execution','running',1,'{"title":"go test /private/secret","toolName":"secret","input":"secret"}','2026-01-01T00:00:00Z');`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	agents, needs, err := readActive(ctx, db, "Studio")
	if err != nil || len(agents) != 1 || len(needs) != 0 {
		t.Fatalf("waiting run without request: %v %v", needs, err)
	}
	steps, err := recentSteps(ctx, db, "t")
	b, _ := json.Marshal([]any{agents, steps})
	if err != nil || len(steps) != 1 || strings.Contains(string(b), "secret") || !strings.Contains(string(b), "Running tests") {
		t.Fatalf("unsafe or missing steps: %s %v", b, err)
	}
	if _, err := db.Exec("INSERT INTO orchestration_v2_projection_runtime_requests VALUES ('t','pending','2026-01-01T00:00:00Z')"); err != nil {
		t.Fatal(err)
	}
	_, needs, err = readActive(ctx, db, "Studio")
	if err != nil || len(needs) != 1 || needs[0]["threadId"] != "t" {
		t.Fatalf("lost pending request: %v %v", needs, err)
	}
}

type quotaTransport func(*http.Request) (*http.Response, error)

func (f quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLimitBackoffAndExpiredLogin(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".credentials.json")
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"claudeAiOauth":{"accessToken":"example","expiresAt":1}}`)
	now := time.Now()
	calls := 0
	client := &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/api/oauth/usage" {
			t.Fatal("unexpected token request")
		}
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	s := usageService{homes: []accountHome{{ID: "work", Path: root, Provider: "claude"}}, client: client}
	store := usageStore{Limits: map[string]limitSample{"work": {Checked: now.UnixMilli(), Windows: []limitWindow{{Used: 68}}}}}
	poll := func(d time.Duration) limitSample {
		s.pollLimits(context.Background(), &store, now.Add(d))
		return store.Limits["work"]
	}
	if sample := poll(0); sample.State != "signedOut" || calls != 0 {
		t.Fatal("expired credential used")
	}
	write(`{"claudeAiOauth":{"accessToken":"example"}}`)
	poll(6 * time.Minute)
	sample := poll(15 * time.Minute)
	if calls != 1 || sample.State != "stale" || sample.Checked != now.UnixMilli() || sample.Windows[0].Used != 68 {
		t.Fatal("lost sample or retried during backoff")
	}
}
