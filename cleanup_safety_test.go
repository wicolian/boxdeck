//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanupEnvironmentAloneProtectsManualFolder(t *testing.T) {
	a := cleanupFixture(t)
	h := &a.cleanup.host
	folder := filepath.Join(h.home, ".cache", "scratch-target")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if !h.cache(t.Context(), "manual", "scratch-target").Eligible {
		t.Fatal("missing positive control")
	}
	child := exec.Command("sleep", "60")
	child.Dir = t.TempDir()
	child.Env = []string{"CARGO_TARGET_DIR=" + folder}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { child.Process.Kill(); child.Wait() }()
	pid := fmt.Sprint(child.Process.Pid)
	if err := os.Symlink(filepath.Join("/proc", pid), filepath.Join(h.proc, pid)); err != nil {
		t.Fatal(err)
	}
	item := h.cache(t.Context(), "manual", "scratch-target")
	if item.Eligible || !strings.Contains(item.Reason, "In use") {
		t.Fatal("environment-only reference left folder selectable")
	}
}

func TestCleanupRecentFileBlocksManualFolder(t *testing.T) {
	a := cleanupFixture(t)
	dir := filepath.Join(a.cfg.home, ".cache", "build-output")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "artifact"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	i := a.cleanup.host.cache(t.Context(), "manual", "build-output")
	if i.Eligible || !strings.Contains(i.Reason, "In use") {
		t.Fatal("a recent file was ignored")
	}
}

func TestCleanupDryRunSkipsPressureAndUsesDailyLimit(t *testing.T) {
	a := cleanupFixture(t)
	ioDir := filepath.Join(a.cleanup.host.proc, "pressure")
	if err := os.MkdirAll(ioDir, 0700); err != nil {
		t.Fatal(err)
	}
	pressure := func(value string) {
		if e := os.WriteFile(filepath.Join(ioDir, "io"), []byte("some avg10=0 avg60="+value+" avg300=0\n"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	pressure("20.1")
	a.checkCleanup()
	if len(a.cleanup.state.Runs) != 0 {
		t.Fatal("dry run during disk pressure")
	}
	pressure("1")
	a.checkCleanup()
	a.cleanup.state.LastAuto = time.Now().Add(-2 * time.Hour).UnixMilli()
	a.checkCleanup()
	if len(a.cleanup.state.Runs) != 1 {
		t.Fatal("dry run repeated within a day")
	}
}

func TestCleanupBlocksUninspectableOwnerAndToolCommands(t *testing.T) {
	a := cleanupFixture(t)
	h := &a.cleanup.host
	dir := filepath.Join(h.proc, "101")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, v string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("status", fmt.Sprintf("Uid:\t%d\n", os.Getuid()))
	if e := os.Symlink("/bin/node", filepath.Join(dir, "exe")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("/outside", filepath.Join(dir, "cwd")); e != nil {
		t.Fatal(e)
	}
	put("cmdline", "node\x00/tool/pnpm.cjs\x00")
	if why := h.useReason(t.Context(), "/elsewhere", "pnpm"); !strings.Contains(why, "pnpm") {
		t.Fatal(why)
	}
	put("cmdline", "npm exec fixture\x00")
	if why := h.useReason(t.Context(), "/elsewhere", "npm"); !strings.Contains(why, "npm") {
		t.Fatal(why)
	}
	if why := h.useReason(t.Context(), "/elsewhere", ""); !strings.Contains(why, "owner") {
		t.Fatal("unreadable process was ignored")
	}
	put("environ", "")
	if why := h.useReason(t.Context(), "/elsewhere", ""); !strings.Contains(why, "owner") {
		t.Fatal("unreadable descriptors were ignored")
	}
	if err := os.Mkdir(filepath.Join(dir, "fd"), 0700); err != nil {
		t.Fatal(err)
	}
	if why := h.useReason(t.Context(), "/elsewhere", ""); why != "" {
		t.Fatal("unrelated process blocked folder")
	}
	target := filepath.Join(h.home, "repo")
	if err := os.Symlink(filepath.Join(target, "file"), filepath.Join(dir, "fd", "4")); err != nil {
		t.Fatal(err)
	}
	if why := h.useReason(t.Context(), target, ""); why == "" {
		t.Fatal("open descriptor ignored")
	}
}

func TestCleanupIgnoredPathsAreCheckedIndividually(t *testing.T) {
	a := cleanupFixture(t)
	h := &a.cleanup.host
	path := t.TempDir()
	if _, e := cleanupCommand(t.Context(), path, "git", "init"); e != nil {
		t.Fatal(e)
	}
	h.exec = cleanupCommand
	if err := os.WriteFile(filepath.Join(path, ".git", "info", "exclude"), []byte("node_modules/\n.env\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "node_modules", "module"), []byte("build"), 0600); err != nil {
		t.Fatal(err)
	}
	if why := h.checkoutBlocker(t.Context(), path); why != "" {
		t.Fatal(why)
	}
	if err := os.WriteFile(filepath.Join(path, ".env"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if why := h.checkoutBlocker(t.Context(), path); !strings.Contains(why, ".env") {
		t.Fatal("no blocker for ignored .env")
	}
}

func TestCleanupNumberedBuildsKeepIndividualConfirmations(t *testing.T) {
	var items []cleanupItem
	for _, tag := range []string{"studio-100:latest", "studio-101:latest", "studio:stable"} {
		i := candidate("image", tag, "Image "+tag, "", 3)
		i.Bytes = observed(int64(10))
		items = append(items, i)
	}
	grouped := groupBuildImages(items)
	if len(grouped) != 2 || grouped[0].Eligible || len(grouped[0].Members) != 2 || *grouped[0].Bytes != 20 || grouped[0].Members[1].ID != items[1].ID {
		t.Fatal("unsafe image group")
	}
}

func TestScratchInventoryRequiresGoneOwnerAndNeverAcceptsRun(t *testing.T) {
	a := cleanupFixture(t)
	h := &a.cleanup.host
	h.tmp = t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{"proof-pid777", "scratch-pid778", "proof-pid779", "proof-unknown", "proof-pid780"} {
		path := filepath.Join(h.tmp, name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if name == "proof-pid779" {
			if err := os.Mkdir(filepath.Join(path, "profile"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		if name != "proof-pid780" {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if e := os.Mkdir(filepath.Join(h.proc, "778"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(h.proc, "778", "status"), []byte("State: S (sleeping)\nUid: 999999\n"), 0600); e != nil {
		t.Fatal(e)
	}
	group := h.scratchGroup(t.Context())
	if group.Eligible || len(group.Members) != 1 || group.Members[0].Name != "proof-pid777" || group.Members[0].Eligible {
		t.Fatalf("unexpected listing %+v", group)
	}
	if s, _ := h.apply(t.Context(), group.Members[0]); s != "skipped" {
		t.Fatal("scratch folder could be removed")
	}
}
