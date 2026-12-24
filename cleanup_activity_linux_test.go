//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureProc(t *testing.T, root string, pid, parent, uid int, name, args string, started int) string {
	t.Helper()
	dir := filepath.Join(root, fmt.Sprint(pid))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{
		"cmdline": args + "\x00",
		"stat":    fmt.Sprintf("%d (%s) S %d 0 0 0 0 0 0 0 0 0 100 0 0 0 0 0 1 0 %d 999999 256", pid, name, parent, started),
		"status":  fmt.Sprintf("Name:\t%s\nUid:\t%d\n", name, uid),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCleanupPackageStoreWriters(t *testing.T) {
	h := cleanupFixture(t).cleanup.host
	if err := os.WriteFile(filepath.Join(h.proc, "uptime"), []byte("1000 2"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, args string
		start      int
		block      bool
	}{
		{"npm", "npm exec server", 100, false},
		{"npm", "npm exec server", 90000, true},
		{"npm", "npx\x00server", 100, false},
		{"npm", "node\x00/tool/npx-cli.js\x00server", 99000, true},
		{"npm", "npm exec server", 0, true},
		{"npm", "npm ci", 100, true},
		{"npm", "npm\x00install", 100, true},
		{"npm", "npm\x00run\x00dev", 99000, false},
		{"pnpm", "node\x00/tool/pnpm.cjs\x00dev", 99000, false},
		{"pnpm", "pnpm\x00--filter\x00client\x00add\x00leaf", 100, true},
		{"pnpm", "pnpm\x00server\x00start", 100, true},
		{"pnpm", "pnpm dlx server", 100, false},
		{"pnpm", "pnpm dlx server", 45000, true},
		{"go", "go build", 100, true},
	} {
		dir := fixtureProc(t, h.proc, 11, 1, os.Getuid(), "node", tc.args, tc.start)
		if err := os.MkdirAll(filepath.Join(dir, "fd"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"cwd", "exe"} {
			if err := os.Symlink("/outside", filepath.Join(dir, name)); err != nil && !os.IsExist(err) {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "environ"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if got := h.useReason(t.Context(), "/unused", tc.tool); (got != "") != tc.block {
			t.Errorf("%q start %d blocked=%v reason %q", tc.args, tc.start, tc.block, got)
		}
	}
}

func TestCleanupSizesBlockedCachesAndCountsOnlySmallManualFolders(t *testing.T) {
	a := cleanupFixture(t)
	h := &a.cleanup.host
	for name, size := range map[string]int64{"large": 90_000_000, "medium": 50_000_000, "tiny": 49_000_000, "go-build": 1} {
		dir := filepath.Join(h.home, ".cache", name)
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		file := filepath.Join(dir, "data")
		if e := os.WriteFile(file, nil, 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Truncate(file, size); e != nil {
			t.Fatal(e)
		}
	}
	fixtureProc(t, h.proc, 33, 1, os.Getuid(), "worker", "worker", 100)
	w := cleanupRequest(a, "GET", "preview", "", true, "")
	if !strings.Contains(w.Body.String(), `"smallCacheCount":1`) {
		t.Fatalf("wrong omitted count %s", w.Body.String())
	}
	items := a.cleanup.previews[0].Items
	if len(items) != 3 || items[0].kind != "go" || items[1].Name != "large" || items[2].Name != "medium" {
		t.Fatalf("unexpected items %+v", items)
	}
	for _, item := range items {
		if item.Eligible || item.Bytes == nil || !strings.Contains(item.Reason, "owner") {
			t.Fatalf("missing blocked size or safety check %+v", item)
		}
	}
}

func TestCleanupHelperIdentityAndArguments(t *testing.T) {
	h := cleanupFixture(t).cleanup.host
	me := os.Getuid()
	fixtureProc(t, h.proc, 21, 1, me, "systemd", "/usr/lib/systemd/systemd\x00--user", 100)
	fixtureProc(t, h.proc, 22, 1, 0, "sshd", "sshd: root", 100)
	fixtureProc(t, h.proc, 23, 1, 99, "sshd", "sshd: other", 100)
	fixtureProc(t, h.proc, 24, 1, 0, "worker", "worker", 100)
	for _, tc := range []struct {
		name, cmd string
		parent    int
		ok        bool
	}{
		{"systemd", "/usr/lib/systemd/systemd\x00--user", 1, true},
		{"systemd", "/usr/lib/systemd/systemd\x00--user", 21, false},
		{"systemd", "systemd", 1, false},
		{"(sd-pam)", "(sd-pam)", 21, true},
		{"(sd-pam)", "(sd-pam)", 24, false},
		{"sshd", "sshd: sample@pts/2", 22, true},
		{"sshd", "sshd: sample@pts/2", 23, false},
		{"sshd", "sshd: sample@pts/2", 24, false},
		{"ssh-agent", "/usr/bin/ssh-agent\x00-s", 1, true},
		{"gpg-agent", "/usr/bin/gpg-agent\x00--daemon", 1, true},
		{"gpg-agent", "/usr/bin/worker\x00gpg-agent", 1, false},
		{"worker", "/usr/bin/ssh-agent", 1, false},
	} {
		dir := fixtureProc(t, h.proc, 25, tc.parent, me, tc.name, tc.cmd, 100)
		if got := h.knownHelper(dir, []byte(tc.cmd+"\x00")); got != tc.ok {
			t.Errorf("%s parent %d got %v", tc.cmd, tc.parent, got)
		}
	}
}

func TestCleanupVerifiedHelperStillProtectsReferencedPath(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("requires unprivileged read permissions")
	}
	h := cleanupFixture(t).cleanup.host
	path := filepath.Join(h.home, ".cache", "example")
	dir := fixtureProc(t, h.proc, 51, 1, os.Getuid(), "ssh-agent", "/usr/bin/ssh-agent\x00-a\x00"+path+"/socket", 100)
	for _, name := range []string{"exe", "cwd"} {
		if err := os.Symlink("/elsewhere", filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "environ"), nil, 0000); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "fd"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := h.useReason(t.Context(), "/unrelated", ""); got != "" {
		t.Fatal(got)
	}
	if got := h.useReason(t.Context(), path, ""); !strings.Contains(got, "references") {
		t.Fatal("ignored helper's command line")
	}
	fixtureProc(t, h.proc, 51, 1, os.Getuid(), "worker", "/usr/bin/ssh-agent", 100)
	if got := h.useReason(t.Context(), "/unrelated", ""); !strings.Contains(got, "owner") {
		t.Fatal("unverified process bypassed guard")
	}
}

func TestCleanupPendingSizeNeverSelectable(t *testing.T) {
	h := cleanupFixture(t).cleanup.host
	if err := os.MkdirAll(filepath.Join(h.home, ".cache", "unknown"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	items, small := h.cachePreview(ctx, 3)
	if len(items) != 1 || !items[0].SizePending || items[0].Eligible || items[0].Bytes != nil || small != 0 {
		t.Fatalf("incomplete scan %#v", items)
	}
}

func TestCleanupNpmReaderUsesVerifyAndInstallBlocksApply(t *testing.T) {
	h := cleanupFixture(t).cleanup.host
	if e := os.MkdirAll(filepath.Join(h.home, ".npm", "_cacache"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(h.proc, "uptime"), []byte("1000 2"), 0600); e != nil {
		t.Fatal(e)
	}
	dir := fixtureProc(t, h.proc, 47, 1, os.Getuid(), "npm exec", "npm exec example", 100)
	for _, name := range []string{"cwd", "exe"} {
		if err := os.Symlink("/outside", filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "fd"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "environ"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	old := h.cache(t.Context(), "npm", "")
	var calls int
	h.exec = func(_ context.Context, _ string, bin string, args ...string) (string, error) {
		calls++
		if bin != "npm" || strings.Join(args, " ") != "cache verify --cache "+filepath.Join(h.home, ".npm") {
			t.Fatalf("unexpected operation %s %v", bin, args)
		}
		return "", nil
	}
	if status, _ := h.apply(t.Context(), old); status != "removed" || calls != 1 {
		t.Fatal("npm reader prevented verification")
	}
	fixtureProc(t, h.proc, 47, 1, os.Getuid(), "npm install", "npm install example", 100)
	if status, _ := h.apply(t.Context(), old); status != "skipped" || calls != 1 {
		t.Fatal("an install did not block a rerun")
	}
}
