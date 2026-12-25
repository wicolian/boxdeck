package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAlertMachineReturnsWithoutRepeatedPush(t *testing.T) {
	m := alertTestManager(t)
	peer := boxCard{Name: "Notebook", URL: "https://example.invalid"}
	snap := alertSnapshot{Box: "Studio", Boxes: []boxCard{peer}}
	for range 3 {
		m.evaluate(snap)
	}
	rows := m.list("open", "", "", "box_unreachable")
	if len(rows) != 1 || rows[0].Severity != "warning" {
		t.Fatalf("expected one warning, got %v", rows)
	}
	now := m.now().Add(time.Hour)
	m.now = func() time.Time { return now }
	repeat, sent := m.raise(Alert{Box: peer.Name, Subject: peer.URL, Rule: "box_unreachable", Title: "Notebook sleeping", Severity: "warning"})
	if repeat.ID != rows[0].ID || repeat.Count != 2 || sent {
		t.Fatal("repeat must update the same alert silently")
	}
	snap.Boxes[0].OK = true
	m.evaluate(snap)
	if len(m.list("open", "", "", "")) != 0 || len(m.list("resolved", "", "", "box_unreachable")) != 1 {
		t.Fatal("recovery did not retain resolved history")
	}
	if _, sent := m.raise(Alert{Box: peer.Name, Subject: peer.URL, Rule: "box_unreachable", Title: "Offline again", Severity: "warning"}); sent {
		t.Fatal("brief recovery caused another push")
	}
}

func TestAlertResolveExactGroupAndPermissions(t *testing.T) {
	a := testApp(t)
	a.cfg.ReadOnlyTokens = []string{"bdr_example"}
	first, _ := a.alerts.raise(Alert{Box: "Studio", Rule: "manual", Subject: "opaque-private", Title: "Review"})
	second, _ := a.alerts.raise(Alert{Box: "Studio", Rule: "manual", Subject: "another", Title: "Review"})
	prior, _ := a.alerts.raise(Alert{Box: "Studio", Rule: "manual", Subject: "done", Title: "Done"})
	a.alerts.resolve(prior.ID)
	path := "/api/alerts/resolve"
	post := func(body, auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		switch auth {
		case "owner":
			r.SetBasicAuth(a.cfg.User, a.cfg.Password)
		case "cross":
			r.SetBasicAuth(a.cfg.User, a.cfg.Password)
			r.Header.Set("Origin", "https://other.invalid")
		case "tv":
			a.tv.data.Devices = []tvDevice{{ID: a.sign("tv:test")}}
			r.AddCookie(&http.Cookie{Name: "boxdeck_tv", Value: "test"})
		case "":
		default:
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	body := `{"ids":["` + first.ID + `","` + prior.ID + `","unknown"]}`
	for _, auth := range []string{"", "cross", "bdr_example", "tv", a.mintActionToken(first.ID, time.Now())} {
		if w := post(body, auth); w.Code != 401 && w.Code != 403 {
			t.Fatalf("unauthorized bulk resolve %s: %d", auth, w.Code)
		}
	}
	for _, bad := range []string{`{"ids":[]}`, `{"ids":["x"],"all":true}`, `{"ids":["x"],"rule":"manual"}`, `{"ids":[""]}`, `{"ids":["x"]} {}`, `{"ids":[` + strings.Repeat(`"x",`, 2000) + `"x"]}`} {
		if w := post(bad, "owner"); w.Code != 400 {
			t.Fatalf("accepted invalid selection: %d", w.Code)
		}
	}
	w := post(body, "owner")
	var counts map[string]int
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &counts) != nil || counts["resolved"] != 1 || counts["unknown"] != 1 || counts["alreadyResolved"] != 1 {
		t.Fatalf("incorrect response: %d %s", w.Code, w.Body.String())
	}
	if w := request(a, "POST", "/api/alerts/"+prior.ID+"/resolve", true); w.Code != 200 {
		t.Fatal("individual route broken")
	}
	reloaded := newApp(a.cfg, a.secret)
	defer reloaded.cancel()
	left := reloaded.alerts.list("open", "", "", "")
	if len(left) != 1 || left[0].ID != second.ID {
		t.Fatal("unselected alert changed or selection not persisted")
	}
	w = request(reloaded, "GET", "/api/alerts", true)
	var data []map[string]any
	if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data) != 3 || data[0]["group"] == nil || data[0]["group"] == data[1]["group"] || strings.Contains(w.Body.String(), "opaque-private") {
		t.Fatal("missing group, collision or leaked subject")
	}
	now := time.Now().Add(24 * time.Hour)
	reloaded.alerts.now = func() time.Time { return now }
	same, _ := reloaded.alerts.raise(Alert{Box: "Studio", Rule: "manual", Subject: "another", Title: "Renamed"})
	if same.ID != second.ID || same.Count != 2 {
		t.Fatal("lost identity across restart")
	}
}

func TestAlertConditionRecoveryAndMissingSamples(t *testing.T) {
	m := alertTestManager(t)
	s := alertSnapshot{Box: "Studio", Agents: []agentInfo{{Pane: "demo", Status: "waiting"}}, Usage: usageResponse{Providers: map[string]usageProviderResponse{"codex": {Quota: &usageQuota{FiveHour: &quotaWindow{Pct: 99}}}}}}
	m.evaluate(s)
	m.evaluate(alertSnapshot{Box: s.Box})
	if len(m.list("open", "", "", "")) != 2 {
		t.Fatal("missing samples treated as recovery")
	}
	s.Agents = []agentInfo{}
	s.Usage.Providers["codex"].Quota.FiveHour.Pct = 30
	m.evaluate(s)
	if len(m.list("resolved", "", "", "")) != 2 {
		t.Fatal("finished agent or recovered quota still open")
	}
	m.recordProbeResult(alertProbe{Name: "test"}, true, "failure")
	m.recordProbeResult(alertProbe{Name: "test"}, false, "")
	if len(m.list("open", "", "", "")) != 0 {
		t.Fatal("recovery created another open problem")
	}
}

func TestAlertBulkResolveFailureRestoresInbox(t *testing.T) {
	a := testApp(t)
	alert, _ := a.alerts.raise(Alert{Title: "Keep", Rule: "manual", Subject: "private"})
	a.alerts.path = t.TempDir()
	r := httptest.NewRequest("POST", "/api/alerts/resolve", strings.NewReader(`{"ids":["`+alert.ID+`"]}`))
	r.SetBasicAuth(a.cfg.User, a.cfg.Password)
	w := httptest.NewRecorder()
	before := len(a.alerts.eventsAfter(0))
	a.ServeHTTP(w, r)
	if w.Code != 500 || len(a.alerts.list("open", "", "", "")) != 1 || len(a.alerts.eventsAfter(0)) != before {
		t.Fatal("failed save acknowledged or published a resolution")
	}
}

func TestQuotaRecoveryUsesVerifiedSampleOrElapsedReset(t *testing.T) {
	m := alertTestManager(t)
	now := m.now()
	q := &usageQuota{SevenDay: &quotaWindow{Pct: 97, ResetsAt: now.Add(time.Hour).Format(time.RFC3339)}}
	s := alertSnapshot{Box: "Studio", Usage: usageResponse{Providers: map[string]usageProviderResponse{"claude": {Quota: q}}}}
	m.evaluate(s)
	check := func(n int) {
		t.Helper()
		if len(m.list("open", "", "", "quota_high")) != n {
			t.Fatalf("expected %d open", n)
		}
	}
	check(1)
	q.Error = "rate limited"
	q.SevenDay.Pct = 3
	q.SampledAt = now.Add(-time.Minute).Format(time.RFC3339)
	m.evaluate(s)
	check(1)
	m.now = func() time.Time { return now.Add(5 * time.Minute) }
	q.SampledAt = now.Add(time.Minute).Format(time.RFC3339)
	m.evaluate(s)
	check(0)
	q.Error = ""
	q.SevenDay.Pct = 97
	q.SampledAt = m.now().Format(time.RFC3339)
	m.evaluate(s)
	check(1)
	q.SevenDay = nil
	m.evaluate(s)
	check(1)
	m.now = func() time.Time { return now.Add(2 * time.Hour) }
	m.evaluate(s)
	check(0)
}
