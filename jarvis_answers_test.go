package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestJarvisLimitFreshnessAndAccountChoice(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "0")
	a := testApp(t)
	now := time.Now()
	a.usage.homes = []accountHome{
		{ID: "extra", Provider: "claude", Label: "Extra"},
		{ID: "codex", Provider: "codex", Label: "Codex"},
		{ID: "claudeAgent", Provider: "claude", Label: "Claude"},
	}
	sample := func(used float64, age time.Duration) limitSample {
		return limitSample{State: "ok", Checked: now.Add(-age).UnixMilli(), Windows: []limitWindow{
			{ID: "weekly", Label: "Weekly", Used: used, Reset: now.Add(time.Hour).UnixMilli()},
		}}
	}
	claude := sample(3, 20*time.Minute)
	claude.Windows = append(claude.Windows,
		limitWindow{ID: "session", Used: 1, Reset: now.Add(time.Hour).UnixMilli()},
		limitWindow{ID: "session", Used: 99, Reset: now.Add(-time.Minute).UnixMilli()})
	limits := map[string]limitSample{"extra": sample(90, time.Minute), "codex": sample(30, time.Minute), "claudeAgent": claude}
	a.usage.store.Limits = limits
	if got := a.jarvisLimits("how much quota is left"); got != "Claude has 97 percent of the week left, as of 20 minutes ago. Codex has 70 percent of the week left." {
		t.Errorf("provider order or age: %q", got)
	}
	const question = "how much claude do i have left"
	limits["claudeAgent"] = sample(3, time.Hour)
	if got := a.jarvisLimits(question); !strings.Contains(got, "10 percent") || strings.Contains(got, "97 percent") {
		t.Errorf("expired main account hid a current alternative: %q", got)
	}
	limits["extra"] = limitSample{State: "error"}
	if got := a.jarvisLimits(question); strings.Contains(got, "percent") || strings.Contains(strings.ToLower(got), "sign") {
		t.Errorf("expired data is not a login failure: %q", got)
	}
	limits["claudeAgent"] = limitSample{State: "signedOut", Windows: claude.Windows}
	if got := a.jarvisLimits(question); !strings.Contains(strings.ToLower(got), "sign in") || strings.Contains(got, "percent") {
		t.Errorf("signed-out account needs sign-in guidance: %q", got)
	}
}

func TestJarvisSpokenSummary(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	a.cfg.Tokens = []string{"bd_owner"}
	w := bearerRequest(a, "POST", "/api/jarvis/ask", "bd_owner", `{"text":"What's running?","reply":"text","device":"desk"}`)
	var all jarvisReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &all) != nil || all.Say != "Four agents are working: one each in Atlas, Clover, Comet and Orchid." {
		t.Errorf("missing project or waiting agent counted: %q", all.Say)
	}
	// One project appears twice. The waiting agent belongs to neither count.
	agents := a.mind.liveData(false)["agents"].([]object)
	agents[2]["projectId"] = "p1"
	a.mind.live.Store(&object{"agents": []object{agents[0], agents[1], agents[2], agents[4]}})
	for _, tc := range []struct{ question, want string }{
		{"What's running?", "Three agents are working: two in Orchid, one in Atlas."},
		{"How much Claude do I have left?", "Claude has 36 percent of the week left."},
		{"How is Notebook?", "Notebook's disk is 94 percent full."},
	} {
		w := bearerRequest(a, "POST", "/api/jarvis/ask", "bd_owner", `{"text":"`+tc.question+`","reply":"text","device":"desk"}`)
		var reply jarvisReply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || !strings.HasPrefix(reply.Say, tc.want) {
			t.Errorf("%s got %d %q, want %q first", tc.question, w.Code, reply.Say, tc.want)
		}
	}
}
