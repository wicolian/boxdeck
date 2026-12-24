package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUsageStartupOnlyRemovesOldLedgerTemps(t *testing.T) {
	home := t.TempDir()
	s := newUsageService(config{home: home})
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(filepath.Join(dir, ".usage-dir.tmp"), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.now = func() time.Time { return now }
	files := map[string]time.Duration{".usage-old.tmp": 11 * time.Minute, ".usage-recent.tmp": 9 * time.Minute, ".usage-old.tmp.bak": time.Hour, "usage-test.tmp": time.Hour, "usage.json": time.Hour, ".usage-dir.tmp/.usage-nested.tmp": time.Hour}
	for name, age := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(s.path, filepath.Join(dir, ".usage-link.tmp")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.start(ctx)
	if _, err := os.Lstat(filepath.Join(dir, ".usage-old.tmp")); !os.IsNotExist(err) {
		t.Fatal("abandoned usage save retained")
	}
	for _, name := range []string{".usage-recent.tmp", ".usage-old.tmp.bak", "usage-test.tmp", "usage.json", ".usage-dir.tmp/.usage-nested.tmp", ".usage-link.tmp"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("removed unrelated entry %s", name)
		}
	}
}

func TestUsageShutdownKeepsLastCompleteLedger(t *testing.T) {
	s := newUsageService(config{home: t.TempDir()})
	if err := s.save(t.Context(), emptyUsageStore()); err != nil {
		t.Fatal(err)
	}
	before := mustRead(t, s.path)
	s.stop()
	if err := s.save(t.Context(), usageStore{Version: 999}); err != context.Canceled {
		t.Fatal("save started after shutdown")
	}
	if string(mustRead(t, s.path)) != string(before) {
		t.Fatal("ledger changed after shutdown")
	}
}
