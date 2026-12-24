package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type accountHome struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Provider string `json:"provider"`
	Path     string `json:"path"`
}

func accountHomes(c config) []accountHome {
	var homes []accountHome
	seen := map[string]bool{}
	add := func(h accountHome) {
		if (h.Provider != "claude" && h.Provider != "codex") || h.Path == "" {
			return
		}
		h.Path = filepath.Clean(expandHome(h.Path, c.home))
		if real, e := filepath.EvalSymlinks(h.Path); e == nil {
			h.Path = real
		}
		if seen[h.Path] {
			return
		}

		if h.ID == "" {
			h.ID = strings.TrimPrefix(filepath.Base(h.Path), ".")
		}
		for _, old := range homes {
			if old.ID == h.ID {
				return
			}
		}
		if h.Label == "" {
			h.Label = h.ID
		}
		seen[h.Path] = true
		homes = append(homes, h)
	}
	for _, h := range c.Accounts {
		add(h)
	}
	// Only map known login directories. T3 metadata must never introduce
	// arbitrary scan roots or supply providers' HTTP destinations.
	var t3 struct {
		Providers map[string]struct {
			Driver string
			Config struct {
				Home string `json:"homePath"`
			}
		} `json:"providerInstances"`
	}
	b, _ := os.ReadFile(filepath.Join(c.home, ".t3", "userdata", "settings.json"))
	if json.Unmarshal(b, &t3) == nil {
		var ids []string
		for id := range t3.Providers {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			p := t3.Providers[id]
			path := filepath.Clean(expandHome(p.Config.Home, c.home))
			if filepath.Dir(path) != c.home {
				continue
			}
			provider := ""
			if p.Driver == "claudeAgent" && strings.HasPrefix(filepath.Base(path), ".claude-") {
				provider = "claude"
			}
			if p.Driver == "codex" && strings.HasPrefix(filepath.Base(path), ".codex-") {
				provider = "codex"
			}
			if provider != "" {
				add(accountHome{id, id, provider, path})
			}
		}
	}
	add(accountHome{"claudeAgent", "Claude", "claude", filepath.Join(c.home, ".claude")})
	add(accountHome{"codex", "Codex", "codex", codexRoot(c.home)})
	add(accountHome{ID: "codex-default", Provider: "codex", Path: filepath.Join(c.home, ".codex")})
	for _, pattern := range []string{".claude*/.credentials.json", ".codex*/auth.json"} {
		files, _ := filepath.Glob(filepath.Join(c.home, pattern))
		for _, file := range files {
			h := accountHome{Path: filepath.Dir(file), Provider: "claude"}
			if filepath.Base(file) == "auth.json" {
				h.Provider = "codex"
			}
			add(h)
		}
	}
	return homes
}

type limitWindow struct {
	ID       string  `json:"id"`
	Label    string  `json:"label"`
	Used     float64 `json:"usedPct"`
	Reset    int64   `json:"resetsAt"`
	Duration int64   `json:"durationMs"`
}
type limitSample struct {
	Plan    string
	State   string
	Checked int64
	Windows []limitWindow
	Next    time.Time
}

func (s limitSample) account(h accountHome, now time.Time) object {
	if s.State == "" {
		s.State = "error"
	}
	if s.State == "ok" && now.UnixMilli()-s.Checked > int64(15*time.Minute/time.Millisecond) {
		s.State = "stale"
	}
	if s.Windows == nil {
		s.Windows = []limitWindow{}
	}
	return object{"id": h.ID, "label": h.Label, "provider": h.Provider, "plan": s.Plan, "state": s.State, "checkedAt": s.Checked, "source": h.Provider, "windows": s.Windows}
}
func (a *app) limitAccounts() []object {
	now := time.Now()
	out := []object{}
	if a.mind.demo {
		for i, h := range []accountHome{{"codex", "Codex", "codex", ""}, {"claudeAgent", "Claude", "claude", ""}} {
			sample := limitSample{Plan: "Pro", State: "ok", Checked: now.UnixMilli(), Windows: []limitWindow{{"weekly", "Weekly", float64(32 + 32*i), now.Truncate(24 * time.Hour).Add(96 * time.Hour).UnixMilli(), 604800000}}}
			out = append(out, sample.account(h, now))
		}
		return out
	}
	a.usage.mu.RLock()
	defer a.usage.mu.RUnlock()
	for _, h := range a.usage.homes {
		out = append(out, a.usage.store.Limits[h.ID].account(h, now))
	}
	return out
}

// The display and voice report the tightest active window on the main
// account, falling back to the first usable account for that provider.
// Without a reading, keep the main account's status for sign-in guidance.
func providerLimit(accounts []object, provider string, now int64) (account object, window *limitWindow) {
	for _, a := range accounts {
		name, _ := a["provider"].(string)
		if displayProvider(name) != provider {
			continue
		}
		main := a["id"] == "claudeAgent" || a["id"] == "codex"
		if account == nil || main && window == nil {
			account = a
		}
		checked, _ := a["checkedAt"].(int64)
		if a["state"] != "ok" && !(a["state"] == "stale" && checked > 0 && now-checked < time.Hour.Milliseconds()) {
			continue
		}
		windows, _ := a["windows"].([]limitWindow)
		var tightest *limitWindow
		for i := range windows {
			w := &windows[i]
			if (w.ID != "weekly" && w.ID != "session") || (w.Reset > 0 && w.Reset <= now) {
				continue
			}
			if tightest == nil || w.Used > tightest.Used || w.Used == tightest.Used && w.ID == "weekly" {
				tightest = w
			}
		}
		if tightest != nil && (window == nil || main) {
			account, window = a, tightest
			if main {
				break
			}
		}
	}
	return account, window
}

func (s *usageService) pollLimits(ctx context.Context, store *usageStore, now time.Time) {
	next := map[string]limitSample{}
	primary := filepath.Join(s.cfg.home, ".claude")
	if p, e := filepath.EvalSymlinks(primary); e == nil {
		primary = p
	}
	for _, h := range s.homes {
		sample := store.Limits[h.ID]
		if !now.Before(sample.Next) {
			sample.Next = now.Add(5 * time.Minute)
			var state string
			if h.Provider == "codex" {
				state = sample.readCodex(ctx, h, s.client)
			} else {
				target := &usageStore{}
				if h.Path == primary {
					target = store
				}
				state = sample.readClaude(ctx, h, target, s.client, now)
			}
			if state == "limited" {
				sample.Next = now.Add(30 * time.Minute)
				state = "error"
			}
			if state == "error" && sample.Checked != 0 {
				state = "stale"
			}
			if state == "ok" {
				sample.Checked = now.UnixMilli()
			}
			sample.State = state
		}
		next[h.ID] = sample
	}
	store.Limits = next
}

func (s *limitSample) readClaude(ctx context.Context, h accountHome, store *usageStore, client *http.Client, now time.Time) string {
	path := filepath.Join(h.Path, ".credentials.json")
	var data []byte
	if filepath.Base(h.Path) == ".claude" {
		data, _ = readClaudeCredentials(ctx, path)
	} else {
		data, _ = os.ReadFile(path)
	}
	var login struct {
		OAuth struct {
			Plan string `json:"subscriptionType"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(data, &login) != nil {
		return "signedOut"
	}
	s.Plan = login.OAuth.Plan
	state := refreshClaudeQuota(ctx, store, data, client, now)
	if state != "ok" {
		return state
	}
	q := store.ClaudeQuota
	var windows []limitWindow
	for _, w := range []struct {
		id, label string
		days      time.Duration
		value     *quotaWindow
	}{
		{"session", "Session", 5 * time.Hour, &q.FiveHour}, {"weekly", "Weekly", 168 * time.Hour, &q.SevenDay}, {"opus", "Opus", 168 * time.Hour, q.Opus}, {"sonnet", "Sonnet", 168 * time.Hour, q.Sonnet},
	} {
		if w.value != nil && mindTime(w.value.ResetsAt) > 0 {
			windows = append(windows, limitWindow{w.id, w.label, w.value.Pct, mindTime(w.value.ResetsAt), w.days.Milliseconds()})
		}
	}
	if len(windows) == 0 {
		return "error"
	}
	s.Windows = windows
	return "ok"
}

type codexWindow struct {
	Used     float64 `json:"used_percent"`
	Duration int64   `json:"limit_window_seconds"`
	Reset    int64   `json:"reset_at"`
}

func (s *limitSample) readCodex(ctx context.Context, h accountHome, client *http.Client) string {
	var auth struct {
		Tokens struct {
			Access  string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	b, e := os.ReadFile(filepath.Join(h.Path, "auth.json"))
	if e != nil || json.Unmarshal(b, &auth) != nil || auth.Tokens.Access == "" || auth.Tokens.Account == "" {
		return "signedOut"
	}
	req, e := http.NewRequestWithContext(ctx, "GET", "https://chatgpt.com/backend-api/wham/usage", nil)
	if e != nil {
		return "error"
	}
	req.Header.Set("Authorization", "Bearer "+auth.Tokens.Access)
	req.Header.Set("ChatGPT-Account-Id", auth.Tokens.Account)
	req.Header.Set("User-Agent", "codex_cli_rs")
	res, e := client.Do(req)
	if e != nil {
		return "error"
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return "signedOut"
	case 429:
		return "limited"
	case 200:
	default:
		return "error"
	}
	var payload struct {
		Plan string `json:"plan_type"`
		Rate struct {
			Primary   codexWindow `json:"primary_window"`
			Secondary codexWindow `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&payload) != nil {
		return "error"
	}
	var windows []limitWindow
	for _, w := range []codexWindow{payload.Rate.Primary, payload.Rate.Secondary} {
		if w.Duration <= 0 || w.Reset <= 0 {
			continue
		}
		id, label := "session", "Session"
		if w.Duration == 604800 {
			id, label = "weekly", "Weekly"
		}
		windows = append(windows, limitWindow{id, label, w.Used, w.Reset * 1000, w.Duration * 1000})
	}
	if len(windows) == 0 {
		return "error"
	}
	s.Windows, s.Plan = windows, payload.Plan
	return "ok"
}
