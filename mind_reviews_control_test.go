package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const exampleQueue = `{"version":1,"automatic":true,"defaults":{"provider":"studio","model":"oak","effort":"low"},"repos":{},"prs":{}}`

func TestReviewControlRespectsOwnerAndScope(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.app.cfg.Tokens = []string{"bd_full"}
	h.app.cfg.ReadOnlyTokens = []string{"bdr_display"}
	h.app.cfg.Jarvis.Tokens = []string{"bdj_phone"}
	h.app.tv.data.Devices = []tvDevice{{ID: h.app.sign("tv:screen")}}
	h.write(h.state, reviewControlFile, exampleQueue)
	for _, auth := range []string{"", "basic", "cross", "forged", "tv", "bd_full", "bdr_display", "bdj_phone"} {
		for _, req := range [][2]string{{"/settings", ""}, {"/automatic", `{"automatic":false}`}, {"/sample-1/message", `{"note":"hello"}`}} {
			if w := h.request(req[0], req[1], auth); w.Code != 403 {
				t.Fatalf("unexpected access %s %s: %d", auth, req[0], w.Code)
			}
		}
	}
	if h.reads != 0 {
		t.Fatal("rejected request reached GitHub")
	}
	h.add(2)["reviewRequests"] = nil
	for _, prefix := range []string{"https://github.com/other", "https://github.com@other.invalid/test-org", "https://other.invalid/test-org", "http://github.com/test-org", "https://github.com/test-org%2f.."} {
		if h.request("/add", `{"url":"`+prefix+`/sample/pull/2"}`, "owner").Code != 400 {
			t.Fatal("accepted untrusted link")
		}
	}
	if h.request("/automatic", `{"automatic":false}`, "owner").Code != 200 || h.request("/add", `{"url":" https://github.com/test-org/sample/pull/2/ "}`, "owner").Code != 200 {
		t.Fatal("could not queue ready PR")
	}
	list := h.list()
	if len(list.Reviews) != 2 || list.Automatic == nil || *list.Automatic {
		t.Fatal("missing manual queue")
	}
	for _, row := range list.Reviews {
		if row.State != "waiting" || *row.Reason != "You start these." || !slices.Contains(row.Actions, "start") {
			t.Error("manual queue started or lost a request")
		}
	}
	if h.request("/sample-2/hold", "{}", "owner").Code != 200 || !h.list().Reviews[1].Plan.Hold {
		t.Fatal("manual PR was not held")
	}
	h.prs["2"]["state"] = "MERGED"
	h.app.reviews.next = time.Time{}
	if len(h.list().Reviews) != 1 || len(h.posts) != 0 {
		t.Fatal("closed PR queued or GitHub modified")
	}
}

func TestReviewOverridePinnedToAvailableAccount(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.write(h.state, reviewControlFile, exampleQueue)
	h.add(2)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("USED", "40")
	if err := os.WriteFile(filepath.Join(bin, "t3"), []byte(`#!/bin/sh
[ "$*" = "usage limits" ] || exit 1
echo '{"accounts":[{"id":"demo:studio","limits":{"windows":[{"usedPercent":'"$USED"'}]}}]}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"result":{"structuredContent":{"providers":[{"providerInstanceId":"studio","canRunChildTask":true,"models":[{"id":"oak","options":[{"id":"effort","values":["low","high"]}]}]}]}}}`)
	}))
	defer srv.Close()
	h.app.reviews.cfg.MCP = srv.URL + "/mcp"
	h.app.reviews.token = "sample"
	body := `{"head":"` + h.head + `","settings":{"provider":"studio","model":"oak","effort":"high","note":"$(false)","depth":"deep"}}`
	for _, word := range []string{"studio", "oak", "high", "deep", "$(false)"} {
		if h.request("/sample-1/edit", strings.Replace(body, word, map[string]string{"studio": "alternate", "oak": "elm", "high": "extreme", "deep": "wide", "$(false)": strings.Repeat("x", 2001)}[word], 1), "owner").Code != 409 {
			t.Fatal("invalid setting saved")
		}
	}
	if h.request("/sample-1/edit", body, "owner").Code != 200 {
		t.Fatal("valid override rejected")
	}
	h.prs["1"]["headRefOid"] = strings.Repeat("b", 40)
	h.app.reviews.next = time.Time{}
	rows := h.list().Reviews
	if rows[0].Plan.Override.Note != "$(false)" || rows[1].Plan.Override.Note != "" {
		t.Fatal("override lost or leaked to sibling")
	}
	if h.request("/sample-1/start", body, "owner").Code != 409 {
		t.Fatal("queued a different commit")
	}
	h.write(h.root, ".paused/sample-2", "")
	t.Setenv("USED", "100")
	if w := h.request("/sample-2/start", body, "owner"); w.Code != 409 || !strings.Contains(w.Body.String(), "at its limit") {
		t.Fatal("exhausted account not blocked")
	}
	t.Setenv("USED", "0")
	if h.request("/sample-2/start", body, "owner").Code != 200 {
		t.Fatal("round limit prevented manual start")
	}
	for _, row := range h.list().Reviews {
		if row.Number == 2 && (row.State != "waiting" || !row.Plan.Start) {
			t.Fatal("manual start lost")
		}
	}
}

func TestReviewStopAndSteerBoundToLaunchReceipt(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.write(h.state, reviewControlFile, exampleQueue)
	h.write(h.root, ".slack/sample-1.timing.json", fmt.Sprintf(`{"run":"round","head":"%s","started":%d}`, h.head, time.Now().Unix()))
	dir := "main/runs/sample-1/round/artifacts/"
	h.write(h.root, dir+"reviewer.json", `{"threadId":"t0","runId":"first","settings":{"model":"oak","effort":"high","note":"private"}}`)
	live := object{"agents": []object{{"threadId": "t0", "title": "Review sample #1"}}}
	h.app.mind.live.Store(&live)
	var writes atomic.Int32
	var moved atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Params struct {
				Name      string
				Arguments object
			}
		}
		if json.NewDecoder(r.Body).Decode(&call) != nil {
			t.Error("invalid call")
		}
		p := call.Params
		if p.Arguments["threadId"] != "t0" {
			t.Error("changed thread")
		}
		reply := object{"threadId": "t0", "runId": "first"}
		switch p.Name {
		case "t3_thread_read":
			run := "first"
			if moved.Load() {
				run = "replacement"
			}
			reply = object{"thread": object{"threadId": "t0", "activeRunId": run, "status": "running"}}
		case "t3_thread_send":
			if p.Arguments["mode"] != "steer" || !strings.HasSuffix(fmt.Sprint(p.Arguments["message"]), "focus") {
				t.Error("message was not a steer")
			}
			writes.Add(1)
			reply["delivery"] = "steered"
		case "t3_thread_interrupt":
			if p.Arguments["runId"] != "first" {
				t.Error("wrong run")
			}
			if _, err := os.Stat(filepath.Join(h.root, dir, "cancelled")); err != nil {
				t.Error("interrupt before blocking the post")
			}
			writes.Add(1)
			reply["status"] = "interrupt_requested"
		default:
			t.Error("unexpected T3 call")
		}
		jsonReply(w, 200, object{"result": object{"structuredContent": reply}})
	}))
	defer srv.Close()
	h.app.reviews.cfg.MCP = srv.URL + "/mcp"
	h.app.reviews.token = "sample"
	body := `{"threadId":"t0","runId":"first","confirm":true,"note":"focus"}`
	if h.request("/sample-1/message", body, "owner").Code != 200 {
		t.Fatal("steer failed")
	}
	moved.Store(true)
	if h.request("/sample-1/stop", body, "owner").Code != 409 {
		t.Fatal("interrupted replacement")
	}
	moved.Store(false)
	if h.request("/sample-1/stop", strings.Replace(body, "true", "false", 1), "owner").Code != 409 {
		t.Fatal("stop without confirmation")
	}
	h.write(h.root, dir+"posting", "")
	if h.request("/sample-1/stop", body, "owner").Code != 409 {
		t.Fatal("stop claimed after posting")
	}
	if err := os.Remove(filepath.Join(h.root, dir, "posting")); err != nil {
		t.Fatal(err)
	}
	if h.request("/sample-1/stop", body, "owner").Code != 200 || writes.Load() != 2 || len(h.posts) != 0 {
		t.Fatal("stop was not bound to the active review")
	}
}

func TestUnconfirmedReviewStopStillHoldsTheRequest(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.write(h.state, reviewControlFile, exampleQueue)
	h.write(h.root, ".slack/sample-1.timing.json", fmt.Sprintf(`{"run":"round","head":"%s","started":%d}`, h.head, time.Now().Unix()))
	h.write(h.root, "main/runs/sample-1/round/artifacts/reviewer.json", `{"threadId":"t0","runId":"first"}`)
	live := object{"agents": []object{{"threadId": "t0", "title": "Review sample #1"}}}
	h.app.mind.live.Store(&live)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Name") == "t3_thread_read" {
			fmt.Fprint(w, `{"result":{"structuredContent":{"thread":{"threadId":"t0","activeRunId":"first","status":"running"}}}}`)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	h.app.reviews.cfg.MCP = srv.URL + "/mcp"
	h.app.reviews.token = "sample"
	if w := h.request("/sample-1/stop", `{"threadId":"t0","runId":"first","confirm":true}`, "owner"); w.Code != 409 || !strings.Contains(w.Body.String(), "Posting is blocked") {
		t.Fatal("ambiguous interrupt was reported as a confirmed stop")
	}
	ended := object{"agents": []object{}}
	h.app.mind.live.Store(&ended)
	row := h.list().Reviews[0]
	if row.State != "waiting" || !row.Plan.Hold || row.Plan.Start || slices.Contains(row.Actions, "message") {
		t.Fatal("lost interrupt receipt let automatic review resume")
	}
}

func TestReviewListSurvivesClosedPageAndOutageKeepsSavedSwitch(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	h := reviewFixtureApp(t)
	h.write(h.state, reviewControlFile, exampleQueue)
	ctx, leave := context.WithCancel(t.Context())
	h.app.reviews.run = func(ctx context.Context, path string, b []byte) ([]byte, error) {
		leave() // The person closes the page while GitHub is answering.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return h.github(ctx, path, b)
	}
	r := httptest.NewRequest("GET", reviewsPath, nil).WithContext(ctx)
	r.AddCookie(&http.Cookie{Name: "boxdeck", Value: h.app.cookieValue(time.Now().Add(time.Hour))})
	h.app.ServeHTTP(httptest.NewRecorder(), r)
	if next := h.list(); next.Stale || len(next.Reviews) != 1 || next.Automatic == nil || !*next.Automatic {
		t.Fatal("a closed page was reported as a GitHub outage")
	}
	h.offline = true
	h.app.reviews.next = time.Time{}
	h.write(h.state, reviewControlFile, strings.Replace(exampleQueue, `"automatic":true`, `"automatic":false`, 1))
	if down := h.list(); !down.Stale || down.Automatic == nil || *down.Automatic {
		t.Fatal("an outage showed an old automatic setting")
	}
}
