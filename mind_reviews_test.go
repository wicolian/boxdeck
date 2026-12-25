package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type reviewFixture struct {
	app                       *app
	t                         *testing.T
	root, state, head, viewer string
	prs                       map[string]object
	offline                   bool
	reads                     int
	posts                     []object
}

func reviewFixtureApp(t *testing.T) *reviewFixture {
	t.Helper()
	a := testApp(t)
	h := &reviewFixture{app: a, t: t, root: t.TempDir(), state: t.TempDir(), head: strings.Repeat("a", 40), viewer: "owner", prs: map[string]object{}}
	a.reviews.cfg = reviewConfig{Root: h.root, State: h.state, Org: "test-org", Login: "owner"}
	a.reviews.run = h.github
	h.add(1)
	return h
}
func (h *reviewFixture) add(n int) object {
	p := object{"number": n, "title": "Review sample", "state": "OPEN", "headRefOid": h.head, "author": object{"login": "author"}, "repository": object{"name": "sample", "owner": object{"login": "test-org"}}, "reviewRequests": object{"nodes": []object{{"requestedReviewer": object{"login": "owner"}}}}}
	h.prs[fmt.Sprint(n)] = p
	return p
}
func (h *reviewFixture) github(_ context.Context, path string, b []byte) ([]byte, error) {
	var payload object
	if err := json.Unmarshal(b, &payload); err != nil {
		h.t.Fatal(err)
	}
	if path == "graphql" {
		h.reads++
		if h.offline {
			return nil, errors.New("unreachable")
		}
		nodes := []object{}
		for _, p := range h.prs {
			if p["state"] == "OPEN" && p["reviewRequests"] != nil {
				nodes = append(nodes, p)
			}
		}
		data := object{"viewer": object{"login": h.viewer}, "search": object{"nodes": nodes}}
		for _, m := range regexp.MustCompile(`(p[0-9]+):repository[^}]+number:([0-9]+)`).FindAllStringSubmatch(payload["query"].(string), -1) {
			data[m[1]] = object{"pr": h.prs[m[2]]}
		}
		return json.Marshal(object{"data": data})
	}
	if path != "repos/test-org/sample/pulls/1/reviews" {
		h.t.Fatal("unexpected GitHub write")
	}
	h.posts = append(h.posts, payload)
	return json.Marshal(object{"user": object{"login": "owner"}, "state": "APPROVED", "commit_id": h.head, "submitted_at": time.Now().Format(time.RFC3339), "html_url": "https://github.com/test-org/sample/pull/1#pullrequestreview-77"})
}
func (h *reviewFixture) request(path, body, auth string) *httptest.ResponseRecorder {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, reviewsPath+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	switch auth {
	case "owner", "cross":
		r.AddCookie(&http.Cookie{Name: "boxdeck", Value: h.app.cookieValue(time.Now().Add(time.Hour))})
		if auth == "cross" {
			r.Header.Set("Origin", "https://other.invalid")
		}
	case "tv":
		r.AddCookie(&http.Cookie{Name: "boxdeck_tv", Value: "screen"})
	case "basic":
		r.SetBasicAuth(h.app.cfg.User, h.app.cfg.Password)
	case "forged":
		r.Header.Set("Authorization", "T3-Session unverified")
	case "":
	default:
		r.Header.Set("Authorization", "Bearer "+auth)
	}
	w := httptest.NewRecorder()
	h.app.ServeHTTP(w, r)
	return w
}
func (h *reviewFixture) write(root, name, text string) {
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		h.t.Fatal(err)
	}
}
func (h *reviewFixture) list() reviewList {
	h.t.Helper()
	w := h.request("", "", "owner")
	var data reviewList
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
		h.t.Fatal("missing review list")
	}
	return data
}
func TestReviewStateFollowsGitHubAndLiveT3(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	now := time.Now()
	for n, state := range []string{"MERGED", "CLOSED"} {
		p := h.add(n + 2)
		p["state"] = state
		p["closedAt"] = now.Format(time.RFC3339)
		h.write(h.root, fmt.Sprintf(".paused/sample-%d", n+2), "")
	}
	h.write(h.root, ".slack/sample-1.timing.json", fmt.Sprintf(`{"run":"round","head":"%s","started":%d}`, h.head, now.Unix()))
	h.write(h.root, "main/runs/sample-1/round/artifacts/rev-sample-1.t3.json", "")
	h.write(h.root, ".paused/sample-4", "")
	h.add(4)
	h.add(5)
	live := object{"stale": false, "agents": []object{{"threadId": "mcp:running", "title": "Review sample #1", "startedAt": now.UnixMilli()}}}
	h.app.mind.live.Store(&live)
	list := h.list()
	if list.Needs == nil || *list.Needs != 1 || len(list.Reviews) != 5 {
		t.Fatal("unexpected count")
	}
	for _, row := range list.Reviews {
		switch row.Number {
		case 2, 3:
			if row.State != "done" || len(row.Actions) > 0 {
				t.Error("terminal PR became actionable")
			}
		case 1:
			if row.State != "reviewing" || row.ThreadID == nil || *row.ThreadID != "mcp:running" || len(row.Actions) > 0 {
				t.Error("live T3 review missing while CLI waits")
			}
		case 4:
			if row.State != "needsYou" || row.Reason == nil || *row.Reason != "decide" || row.Sentence == nil {
				t.Error("open pause needs a decision")
			}
		}
	}
	stopped := false
	h.app.reviews.watcher = memo[*bool]{at: time.Now(), value: &stopped}
	list = h.list()
	for _, row := range list.Reviews {
		if row.State == "reviewing" {
			t.Fatal("reviewer is off")
		}
		if row.Number == 1 && (row.Reason == nil || *row.Reason != "stopped" || row.State != "needsYou") {
			t.Error("interrupted review not labelled")
		}
		if row.Number == 5 && (row.Reason == nil || *row.Reason != "Starts when the reviewer is on") {
			t.Error("missing off reason")
		}
	}
	if h.reads != 1 {
		t.Fatal("list did not batch and cache GitHub reads")
	}
}

func TestReviewReceiptAndFindingsStayOnTheirCommit(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	now := time.Now()
	h.write(h.root, "main/receipts/sample-1.jsonl", fmt.Sprintf(`{"date":"%s","head":"%s","reviewState":"CHANGES_REQUESTED","finding":"Rows go missing. Further detail."}`, now.Format(time.RFC3339), h.head))
	h.write(h.root, ".slack/sample-1.timing.json", fmt.Sprintf(`{"run":"check","head":"%s","status":"POSTED","finished":%d}`, h.head, now.Unix()))
	h.write(h.root, "main/runs/sample-1/check/artifacts/review-payload.json", fmt.Sprintf(`{"commit_id":"%s","comments":[{"path":"small","body":"P3: Label"},{"path":"large","body":"**P1. Rows**"}]}`, h.head))
	h.write(h.root, "main/runs/sample-1/check/artifacts/rev-sample-1.t3.json", `{"threadId":"mcp:finished"}`)
	h.prs["1"]["headRef"] = object{"target": object{"oid": h.head, "pushedDate": now.Format(time.RFC3339)}}
	list := h.list()
	if len(list.Reviews) != 1 {
		t.Fatal("missing posted review")
	}
	r := list.Reviews[0]
	if r.State != "done" || r.Verdict == nil || *r.Verdict != "changesRequested" || r.Sentence == nil || *r.Sentence != "Rows go missing." || r.HeadPushedAt == nil || r.ThreadID == nil || *r.ThreadID != "mcp:finished" || len(r.Findings) != 2 || *r.Findings[0].File != "large" {
		t.Fatal("lost the posted result or treated it as the reviewer's turn")
	}
	h.prs["1"]["comments"] = object{"nodes": []object{{"author": object{"login": "author"}, "createdAt": now.Add(time.Second).Format(time.RFC3339), "bodyText": "I disagree with this finding."}}}
	h.app.reviews.next = time.Time{}
	disputed := h.list().Reviews[0]
	if disputed.State != "needsYou" || disputed.Reason == nil || *disputed.Reason != "decide" {
		t.Fatal("explicit author objection missing")
	}
	h.prs["1"]["headRefOid"] = strings.Repeat("b", 40)
	h.app.reviews.next = time.Time{}
	newer := h.list().Reviews[0]
	if newer.State != "waiting" || newer.Verdict != nil || newer.Sentence != nil || newer.Findings != nil || newer.ThreadID != nil || newer.HeadPushedAt != nil {
		t.Fatal("old result followed a new head")
	}
}

func TestReviewApprovalRequiresFreshOwnerConfirmation(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.app.cfg.Tokens = []string{"bd_full"}
	h.app.cfg.ReadOnlyTokens = []string{"bdr_screen"}
	h.app.cfg.Jarvis.Tokens = []string{"bdj_phone"}
	h.app.tv.data.Devices = []tvDevice{{ID: h.app.sign("tv:screen")}}
	path := "/sample-1/approve"
	body := fmt.Sprintf(`{"head":"%s","note":"Checked this version.","confirm":true}`, h.head)
	for _, auth := range []string{"", "basic", "bd_full", "bdr_screen", "bdj_phone", "tv", "forged", "cross"} {
		if w := h.request(path, body, auth); w.Code != 403 {
			t.Fatalf("non-owner approval returned %d", w.Code)
		}
	}
	for _, auth := range []string{"bdr_screen", "tv"} {
		if w := h.request("", "", auth); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"needsYou":0}` {
			t.Error("screen received more than a count")
		}
		if w := h.request("/sample-1", "", auth); w.Code != 403 {
			t.Error("screen received detail")
		}
	}
	for _, invalid := range []string{strings.Replace(body, "true", "false", 1), strings.Replace(body, "Checked this version.", " ", 1), strings.Replace(body, "Checked this version.", strings.Repeat("x", 1501), 1)} {
		if w := h.request(path, invalid, "owner"); w.Code != 400 {
			t.Error("approval accepted without confirmation and a bounded message")
		}
	}
	if data := h.list(); len(data.Reviews) != 1 || !slices.Contains(data.Reviews[0].Actions, "approve") {
		t.Fatal("missing eligible control")
	}
	for _, field := range []string{"headRefOid", "isDraft", "author", "state"} {
		pr := h.add(1)
		pr[field] = map[string]any{"headRefOid": strings.Repeat("b", 40), "isDraft": true, "author": object{"login": "owner"}, "state": "MERGED"}[field]
		if w := h.request(path, body, "owner"); w.Code != 409 {
			t.Errorf("approved after %s changed", field)
		}
	}
	if len(h.posts) != 0 {
		t.Fatal("a refusal wrote to GitHub")
	}
	h.add(1)
	if w := h.request(path, body, "owner"); w.Code != 200 || len(h.posts) != 1 || h.posts[0]["commit_id"] != h.head || h.posts[0]["event"] != "APPROVE" || h.posts[0]["body"] != "Checked this version." {
		t.Fatal("approval did not pin the confirmed version and message")
	}
	receipt, err := os.ReadFile(filepath.Join(h.root, "main/receipts/sample-1.jsonl"))
	if err != nil || !strings.Contains(string(receipt), "pullrequestreview-77") {
		t.Error("verified receipt was not persisted")
	}
}

func TestReviewStaleAndDemoNeverWrite(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	good := h.list()
	h.offline = true
	h.app.reviews.next = time.Time{}
	stale := h.list()
	if !stale.Stale || stale.Checked == nil || *stale.Checked != *good.Checked || len(stale.Reviews) != 1 || len(stale.Reviews[0].Actions) != 0 || !stale.Reviews[0].ApprovalEligible {
		t.Fatal("stale list lost its age or enabled a write")
	}
	if h.request("/sample-1/skip", "{}", "owner").Code != 503 || h.reads != 2 {
		t.Error("stale action bypassed backoff")
	}
	t.Setenv("BOXDECK_DEMO", "1")
	demo := reviewFixtureApp(t)
	if len(demo.list().Reviews) == 0 {
		t.Fatal("demo is empty")
	}
	for _, action := range []string{"/sample-101/approve", "/sample-101/skip", "/sample-101/resume", "/sample-101/next", "/order"} {
		if demo.request(action, "{}", "owner").Code != 403 {
			t.Fatal("demo action accepted")
		}
	}
	if demo.reads+len(demo.posts) != 0 {
		t.Fatal("demo contacted GitHub")
	}
	for _, dir := range []string{demo.root, demo.state, h.state} {
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatal("unexpected state write")
		}
	}
}
func TestReviewQueueUsesWatcherMarkers(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.add(2)
	apply := func(path, body string) {
		t.Helper()
		if w := h.request(path, body, "owner"); w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(h.state, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	apply("/sample-1/next", "{}")
	if read("priority-review") != "sample#1\n" {
		t.Error("next was not recorded")
	}
	apply("/order", `{"ids":["sample-2","sample-1"]}`)
	if read("queue-order") != "sample#2\nsample#1\n" {
		t.Fatal("unexpected order")
	}
	apply("/sample-1/skip", "{}")
	read("skipped/sample#1")
	if h.request("/sample-1/next", "{}", "owner").Code != 409 {
		t.Error("prioritized a skipped item")
	}
	apply("/sample-1/resume", "{}")
	if _, err := os.Stat(filepath.Join(h.state, "skipped/sample#1")); !os.IsNotExist(err) {
		t.Error("resume kept skip marker")
	}
	if len(h.posts) != 0 {
		t.Fatal("queue operation posted to GitHub")
	}
}

func TestReviewVoiceOnlyAnswersCounts(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	h := reviewFixtureApp(t)
	h.app.cfg.Jarvis.Tokens = []string{"bdj_phone"}
	w := bearerRequest(h.app, "POST", "/api/jarvis/ask", "bdj_phone", `{"device":"voice","text":"What is waiting for my review?","reply":"text"}`)
	var answer jarvisReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &answer) != nil || answer.Intent != "reviews_waiting" || answer.Say != "One review needs your attention." || answer.Confirm != nil || answer.Open != nil {
		t.Fatal("the voice response must be limited to review counts")
	}
	if h.request("/sample-101/approve", "{}", "bdj_phone").Code != 403 || h.reads+len(h.posts) != 0 {
		t.Fatal("Shortcut reached the reviewer")
	}
}

func TestReviewViewerMismatchCannotPost(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.viewer = "different-account"
	w := h.request("/sample-1/approve", fmt.Sprintf(`{"head":"%s","confirm":true,"note":"Checked."}`, h.head), "owner")
	if w.Code != 503 || len(h.posts) != 0 {
		t.Fatal("wrong GitHub viewer could post")
	}
}

func TestReviewFailureIsActionableOnlyForCurrentHead(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.write(h.root, ".slack/sample-1.timing.json", fmt.Sprintf(`{"run":"round","head":"%s","finished":%d,"status":"FAILED"}`, h.head, time.Now().Unix()))
	list := h.list()
	if list.Needs == nil || *list.Needs != 1 || len(list.Reviews) != 1 || list.Reviews[0].Sentence == nil || list.Reviews[0].Reason == nil || *list.Reviews[0].Reason != "reviewerFailed" {
		t.Fatal("silent reviewer failure")
	}
	h.prs["1"]["headRefOid"] = strings.Repeat("d", 40)
	h.app.reviews.next = time.Time{}
	list = h.list()
	if len(list.Reviews) != 1 || list.Reviews[0].State != "waiting" {
		t.Fatal("failure leaked onto a different head")
	}
}
