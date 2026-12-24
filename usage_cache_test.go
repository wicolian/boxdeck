package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use the service boundary so the restart reads the real private JSON store.
func usageCacheFixture(t *testing.T) (string, func() *usageService) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	now := time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC)
	for _, p := range []string{".claude", ".codex/sessions"} {
		if err := os.MkdirAll(filepath.Join(home, p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return home, func() *usageService {
		s := newUsageService(config{home: home})
		s.now = func() time.Time { return now }
		// No login or quota request is part of this test.
		s.store.Limits = map[string]limitSample{}
		for _, h := range s.homes {
			s.store.Limits[h.ID] = limitSample{Next: now.Add(time.Hour)}
		}
		return s
	}
}

func scanUsageCache(t *testing.T, s *usageService) usageResponse {
	t.Helper()
	if err := s.scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s.snapshot(t.Context(), 30)
}

func TestUsageIdleCacheAndSameSizeRewrite(t *testing.T) {
	home, start := usageCacheFixture(t)
	path := filepath.Join(home, ".claude", "session.jsonl")
	copyFixture(t, "testdata/usage/claude-session.jsonl", path)
	s := start()
	scanUsageCache(t, s)
	before, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	scanUsageCache(t, s)
	after, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("idle poll rewrote the ledger")
	}
	data := strings.Replace(string(mustRead(t, path)), `"input_tokens":10,`, `"input_tokens":70,`, 1)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if got := scanUsageCache(t, s).Providers["claude"].Today.Tokens.In; got != 70 {
		t.Fatalf("same-size rewrite billed %d inputs", got)
	}
}

func TestUsageRestartAndAppendPreserveForkAndTurnAccounting(t *testing.T) {
	home, start := usageCacheFixture(t)
	claude := filepath.Join(home, ".claude", "a.jsonl")
	fork := filepath.Join(home, ".claude", "b.jsonl")
	codex := filepath.Join(home, ".codex", "sessions", "session.jsonl")
	for _, path := range []string{claude, fork} {
		copyFixture(t, "testdata/usage/claude-session.jsonl", path)
	}
	copyFixture(t, "testdata/usage/codex-session.jsonl", codex)
	scanUsageCache(t, start())
	appendText := func(path, body string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	appendText(claude, `{"type":"assistant","message":{"id":"claude-msg-2","model":"claude-opus-5","usage":{"input_tokens":22,"output_tokens":21}},"timestamp":"2026-09-17T00:03:00.123456789Z"}`+"\n")
	// Carry forward all three cumulative input counters. The first record
	// has 375 uncached, 100 cached and 25 written. This one has 480, 115 and 25.
	appendText(codex, `{"type":"event_msg","timestamp":"2026-09-17T01:06:00Z","payload":{"type":"token_count","service_tier":"flex","info":{"total_token_usage":{"input_tokens":620,"cached_input_tokens":115,"cache_write_input_tokens":25,"output_tokens":210},"last_token_usage":{"input_tokens":300000}}}}`+"\n")
	s := start()
	result := scanUsageCache(t, s)
	if got := result.Providers["claude"].Today.Tokens; got.In != 22 || got.Out != 21 {
		t.Fatalf("parent replacement or fork counted twice: %+v", got)
	}
	day := result.Providers["codex"].Days[0]
	if got := day.Models["gpt-6-astra@flex+long"].Tokens; got.In != 105 || got.CachedIn != 15 || got.Out != 10 {
		t.Fatalf("lost tier/model or charged cumulative counters: %+v", got)
	}
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	appendText(codex, `{"timestamp":"2026-09-17T01:07:00Z","type":"event_msg","payload":{"type":"token_count","info":`)
	scanUsageCache(t, s)
	appendText(codex, `{"total_token_usage":{"input_tokens":34,"cached_input_tokens":25,"output_tokens":4}}}}`+"\n")
	result = scanUsageCache(t, start())
	if got := result.Providers["claude"].Today.Tokens.In; got != 10 {
		t.Fatalf("forgot surviving fork: %d", got)
	}
	if got := result.Providers["codex"].Today.Tokens; got.In != 489 || got.CachedIn != 140 || got.Out != 214 {
		t.Fatalf("split record or reset lost: %+v", got)
	}
}
