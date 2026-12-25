//go:build linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func cleanupAccess(f os.FileInfo) int64 {
	ts := f.Sys().(*syscall.Stat_t).Atim
	return time.Unix(ts.Sec, ts.Nsec).UnixMilli()
}
func sameCleanupDevice(a, b os.FileInfo) bool {
	return a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev
}
func cleanupInode(f os.FileInfo) uint64 { return f.Sys().(*syscall.Stat_t).Ino }

func (h cleanupHost) orphans(ctx context.Context) []cleanupItem {
	if h.mind == nil || h.mind.db == nil {
		return nil
	}
	entries, _ := os.ReadDir(h.proc)
	var items []cleanupItem
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !entry.IsDir() || integer(entry.Name()) <= 1 {
			continue
		}
		if i := h.orphan(ctx, entry.Name()); i.Eligible {
			items = append(items, i)
		}
	}
	return items
}
func (h cleanupHost) orphan(ctx context.Context, key string) cleanupItem {
	var none cleanupItem
	pid, e := strconv.Atoi(key)
	if e != nil || pid < 2 || pid == os.Getpid() || h.mind == nil || h.mind.db == nil {
		return none
	}
	base := filepath.Join(h.proc, key)
	stat, e := parseProcStat(readFile(filepath.Join(base, "stat")))
	if e != nil || stat.PPID != 1 || stat.PID != pid || stat.Start == 0 {
		return none
	}
	uptime := strings.Fields(readFile(filepath.Join(h.proc, "uptime")))
	if len(uptime) == 0 || number(uptime[0])-float64(stat.Start)/100 <= 7200 {
		return none
	}
	cwd, e := os.Readlink(filepath.Join(base, "cwd"))
	if e != nil || !h.allowed(cwd) {
		return none
	}
	args := strings.Split(readFile(filepath.Join(base, "cmdline")), "\x00")
	exe, e := os.Readlink(filepath.Join(base, "exe"))
	if e != nil || protectedName(filepath.Base(cwd)) {
		return none
	}
	if containerGroup(readFile(filepath.Join(base, "cgroup"))) {
		return none
	}
	headless, server := false, false
	for _, arg := range args {
		if strings.HasPrefix(arg, "--user-data-dir") || strings.HasPrefix(arg, "--profile") || strings.Contains(arg, "agent-browser-profiles") || strings.Contains(arg, "boxdeck") {
			return none
		}
		if arg == "--headless" || strings.HasPrefix(arg, "--headless=") {
			headless = true
		}

	}
	if len(args) > 2 {
		entry, sub := args[1], args[2]
		vite := entry == "vite" || strings.HasSuffix(entry, "/vite/bin/vite.js")
		next := entry == "next" || strings.HasSuffix(entry, "/next/dist/bin/next")
		server = vite && (sub == "" || sub == "dev" || strings.HasPrefix(sub, "--")) || next && sub == "dev"
	}
	name := ""
	switch {
	case browserExecutable(exe) && headless:
		name = "Headless browser"
	case filepath.Base(exe) == "node" && server:
		name = "Development server"
	default:
		return none
	}
	// Parent 1 alone cannot distinguish an orphan from a managed service.
	// Require explicit T3 provenance and a terminal state for the owning run.
	var thread, run string
	for _, v := range strings.Split(readFile(filepath.Join(base, "environ")), "\x00") {
		if v, ok := strings.CutPrefix(v, "T3CODE_THREAD_ID="); ok {
			thread = v
		}
		if v, ok := strings.CutPrefix(v, "T3CODE_RUN_ID="); ok {
			run = v
		}
	}
	if thread == "" || run == "" {
		return none
	}
	var end string
	e = h.mind.db.QueryRowContext(ctx, `SELECT completed_at FROM orchestration_v2_projection_runs WHERE thread_id=? AND run_id=? AND status IN ('completed','failed','cancelled','interrupted')`, thread, run).Scan(&end)
	if e != nil || mindTime(end) <= 0 || mindTime(end) > time.Now().UnixMilli() {
		return none
	}
	i := candidate("orphan", key, name+" (PID "+key+")", "Parent exited, the owning run finished and the process is over two hours old.", 2)
	i.stamp = fingerprint(pid, stat.Start, exe, args, thread, run, end, cwd)
	i.LastUsed = observed(mindTime(end))
	return i
}

func (h cleanupHost) terminate(ctx context.Context, i cleanupItem) bool {
	pid, e := strconv.Atoi(i.key)
	if e != nil || pid < 2 || h.proc != "/proc" {
		return false
	}
	fd, e := unix.PidfdOpen(pid, 0)
	if e != nil {
		return false
	}
	defer unix.Close(fd)
	// Revalidate after pinning the kernel identity. There is no numeric-PID
	// signal fallback on hosts without pidfd support.
	fresh := h.orphan(ctx, i.key)
	if !fresh.Eligible || fresh.stamp != i.stamp || ctx.Err() != nil || unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0) != nil {
		return false
	}
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, e := unix.Poll(poll, 2000)
	return e == nil && n == 1 && poll[0].Revents&unix.POLLIN != 0
}

func cleanupOwned(f os.FileInfo) bool { return f.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid()) }
