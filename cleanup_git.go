package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func (h cleanupHost) git(ctx context.Context, repo string, args ...string) (string, error) {
	return h.exec(ctx, repo, "git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.untrackedCache=false"}, args...)...)
}
func cleanupCanonical(path string) bool {
	real, e := filepath.EvalSymlinks(path)
	return e == nil && real == path
}

func (h cleanupHost) allowedRepo(path string) bool {
	if !h.allowed(path) {
		return false
	}
	for _, r := range h.roots {
		if r != h.home && pathWithin(h.home, r) && pathWithin(r, path) {
			return true
		}
	}
	return false
}

// Inspect linked checkouts only. Never walk a home directory, remove a main
// checkout or use a remote URL supplied by the browser.
func (h cleanupHost) worktrees(ctx context.Context) []cleanupItem {
	var rows []cleanupItem
	seen := map[string]bool{}
	for _, r := range h.roots {
		if !h.allowed(r) {
			continue
		}
		roots := []string{r}
		entries, _ := os.ReadDir(r)
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				roots = append(roots, filepath.Join(r, entry.Name()))
			}
		}
		for _, repo := range roots {
			if ctx.Err() != nil {
				return rows
			}
			if !h.allowed(repo) || !cleanupCanonical(filepath.Join(repo, ".git", "worktrees")) {
				continue
			}
			list, e := h.git(ctx, repo, "worktree", "list", "--porcelain", "-z")
			if e != nil {
				continue
			}
			for _, entry := range strings.Split(list, "\x00") {
				path, ok := strings.CutPrefix(entry, "worktree ")
				if !ok || path == repo || seen[path] || !h.allowedRepo(path) {
					continue
				}
				seen[path] = true
				i := h.tree(ctx, path)
				if i.Eligible || strings.HasPrefix(i.Reason, "Ignored file") || strings.HasPrefix(i.Reason, "In use") {
					rows = append(rows, i)
				}
			}
		}
	}
	return rows
}

var githubOriginRE = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+)$`)

func (h cleanupHost) tree(ctx context.Context, path string) cleanupItem {
	i := candidate("tree", path, "Merged checkout "+filepath.Base(path), "GitHub merged this exact commit. The checkout is clean and idle.", 2)
	reject := func(reason string) cleanupItem { i.block(reason); return i }
	if !h.allowedRepo(path) {
		return reject("Outside allowed repositories")
	}
	file, e := os.Lstat(filepath.Join(path, ".git"))
	if e != nil || !file.Mode().IsRegular() {
		return reject("Not a linked checkout")
	}
	common, e := h.git(ctx, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil || filepath.Base(common) != ".git" || !cleanupCanonical(common) {
		return reject("Cannot verify main repository")
	}
	repo := filepath.Dir(common)
	if repo == path || !h.allowedRepo(repo) {
		return reject("Protected repository")
	}
	i.repo = repo
	branch, e := h.git(ctx, path, "symbolic-ref", "--short", "HEAD")
	if e != nil || branch == "" || strings.HasPrefix(branch, "-") {
		return reject("No branch")
	}
	switch branch {
	case "main", "master", "legacy", "prod":
		return reject("Protected branch")
	}
	head, e := h.git(ctx, path, "rev-parse", "--verify", "HEAD")
	if e != nil || head == "" {
		return reject("No commit")
	}
	if reason := h.checkoutBlocker(ctx, path); reason != "" {
		return reject(reason)
	}
	remote, e := h.git(ctx, repo, "remote", "get-url", "origin")
	match := githubOriginRE.FindStringSubmatch(strings.TrimSuffix(remote, ".git"))
	if e != nil || match == nil || protectedName(match[1]) {
		return reject("Cannot verify GitHub repository")
	}
	prs, e := h.exec(ctx, h.home, "gh", "pr", "list", "--repo", match[1], "--head", branch, "--state", "all", "--limit", "100", "--json", "state,headRefOid,isCrossRepository")
	var list []struct {
		State, HeadRefOid string
		IsCrossRepository bool
	}
	if e != nil || json.Unmarshal([]byte(prs), &list) != nil || len(list) >= 100 {
		return reject("Cannot verify pull requests")
	}
	merged := false
	for _, p := range list {
		if p.State == "OPEN" {
			return reject("Open pull request")
		}
		if p.State == "MERGED" && !p.IsCrossRepository && p.HeadRefOid == head {
			merged = true
		}
	}
	if !merged {
		return reject("Unpushed changes or no matching merge")
	}
	if h.mind == nil || h.mind.db == nil {
		return reject("Cannot verify thread activity")
	}
	var active int
	e = h.mind.db.QueryRowContext(ctx, `SELECT count(*) FROM orchestration_v2_projection_threads WHERE deleted_at IS NULL AND archived_at IS NULL AND
 (json_extract(payload_json,'$.worktreePath')=? OR json_extract(payload_json,'$.branch')=?)`, path, branch).Scan(&active)
	if e != nil || active != 0 {
		return reject("Open thread or activity unknown")
	}
	h.measure(ctx, path, &i)
	if !i.Eligible {
		return i
	}
	// Re-read status after potentially slow remote and filesystem checks.
	current, e := h.git(ctx, path, "rev-parse", "--verify", "HEAD")
	if e != nil || current != head {
		return reject("Head changed")
	}
	if reason := h.checkoutBlocker(ctx, path); reason != "" {
		return reject(reason)
	}
	if reason := h.useReason(ctx, path, ""); reason != "" {
		return reject(reason)
	}
	i.stamp = fingerprint(i.stamp, repo, branch, head)
	return i
}

// NUL-delimited porcelain preserves whitespace and newlines in ignored paths.
func (h cleanupHost) checkoutBlocker(ctx context.Context, path string) string {
	status, err := h.git(ctx, path, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored", "--ignore-submodules=none")
	if err != nil {
		return "Cannot check checkout status"
	}
	for _, entry := range strings.Split(status, "\x00") {
		if entry == "" {
			continue
		}
		name, ignored := strings.CutPrefix(entry, "!! ")
		if !ignored {
			return "Uncommitted or untracked files"
		}
		parts := strings.Split(name, "/")
		rebuildable := false
		for _, part := range parts[:len(parts)-1] {
			switch part {
			case "node_modules", "dist", ".next", ".turbo", "target", "coverage":
				rebuildable = true
			}
		}
		if !rebuildable || strings.HasPrefix(filepath.Base(name), ".env") {
			return "Ignored file: " + name
		}
	}
	return ""
}
