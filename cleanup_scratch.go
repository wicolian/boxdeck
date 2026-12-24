package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var scratchName = regexp.MustCompile(`(?i)(^|[_.-])(proof|scratch)([_.-]|$)`)
var scratchPID = regexp.MustCompile(`(?:^|[._-])pid[-_]?([0-9]+)(?:[._-]|$)`)

// Temporary directories never go through apply, even with a confirmation.
// A name and an old mtime alone do not establish that the owner exited.
func (h cleanupHost) scratchGroup(ctx context.Context) cleanupItem {
	group := candidate("scratch", "tmp", "Finished proofs and scratch folders", "Read-only inventory of inactive temporary work.", 3)
	group.block("Listing only")
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if h.tmp == "" || !cleanupCanonical(h.tmp) {
		return group
	}
	entries, e := os.ReadDir(h.tmp)
	if e != nil {
		return group
	}
	size := int64(0)
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		name := entry.Name()
		if !entry.IsDir() || protectedName(name) || !scratchName.MatchString(name) {
			continue
		}
		path := filepath.Join(h.tmp, name)
		root, e := entry.Info()
		if e != nil || !cleanupOwned(root) || time.Since(root.ModTime()) < 24*time.Hour || !cleanupCanonical(path) {
			continue
		}
		if !h.scratchOwnerGone(path) || h.useReason(ctx, path, "") != "" {
			continue
		}
		bytes, last, ok := h.inspectScratch(ctx, path, root)
		if !ok {
			continue
		}
		i := candidate("scratch", name, name, "Owner exited and no use was detected in the past day.", 3)
		i.block("Listing only")
		i.Bytes, i.LastUsed = &bytes, &last
		size += bytes
		group.Members = append(group.Members, i)
	}
	if len(group.Members) > 0 {
		group.Bytes = &size
		group.Name = fmt.Sprintf("Finished proofs and scratch folders (%d)", len(group.Members))
	}
	return group
}

func (h cleanupHost) scratchOwnerGone(path string) bool {
	pid := ""
	if match := scratchPID.FindStringSubmatch(filepath.Base(path)); len(match) > 0 {
		pid = match[1]
	}
	for _, marker := range []string{".owner-pid", "owner.pid", ".owner.pid"} {
		p := filepath.Join(path, marker)
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || !cleanupOwned(info) || info.Size() > 24 {
			return false
		}
		v := strings.TrimSpace(readFile(p))
		if pid != "" && pid != v {
			return false
		}
		pid = v
	}
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 1 || strconv.Itoa(n) != pid {
		return false
	}
	_, err = os.Stat(filepath.Join(h.proc, pid))
	return os.IsNotExist(err)
}

func (h cleanupHost) inspectScratch(ctx context.Context, path string, root os.FileInfo) (int64, int64, bool) {
	var size, last int64
	err := filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		info, e := d.Info()
		if e != nil || !cleanupOwned(info) || !sameCleanupDevice(root, info) || (!info.Mode().IsRegular() && !info.IsDir()) || time.Since(info.ModTime()) < 24*time.Hour {
			return errRecent
		}
		name := strings.ToLower(d.Name())
		if name == ".git" {
			if !d.IsDir() {
				return errRecent
			}
			repo := filepath.Dir(p)
			status, e := h.git(ctx, repo, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none")
			if e != nil || status != "" {
				return errRecent
			}
			pending, e := h.git(ctx, repo, "rev-list", "--max-count=1", "HEAD", "--branches", "--tags", "--not", "--remotes")
			if e != nil || pending != "" {
				return errRecent
			}
		} else if cleanupMarker(name, d.IsDir()) || (d.IsDir() && protectedName(name)) {
			return errRecent
		}
		size += info.Size()
		last = max(last, info.ModTime().UnixMilli())
		return nil
	})
	return size, last, err == nil
}
