package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cleanupHost struct {
	tmp       string
	active    *cleanupActivity
	automatic bool
	proc      string
	home      string
	roots     []string
	mind      *mindService
	exec      func(context.Context, string, string, ...string) (string, error)
	space     func(string) (*int64, *int64)
}

func cleanupCommand(ctx context.Context, dir, bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	// Pin tool roots. Do not inherit repository, Docker context or package
	// settings which could redirect a destructive command to another host.
	keys := []string{"HOME", "PATH", "LANG", "XDG_RUNTIME_DIR"}
	if bin == "gh" {
		keys = append(keys, "GH_TOKEN", "GITHUB_TOKEN")
	}
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "GOENV=off", "GOTOOLCHAIN=local", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "npm_config_ignore_scripts=true", "npm_config_userconfig=/dev/null")
	if bin == "go" {
		cmd.Env = append(cmd.Env, "GOCACHE="+filepath.Join(dir, ".cache", "go-build"))
	}
	out := &boundedOutput{limit: 16 << 20}
	cmd.Stdout = out
	if e := cmd.Run(); e != nil {
		return "", e
	}
	return strings.TrimSpace(out.String()), nil
}

func cleanupSpace(home string) (*int64, *int64) {
	s, e := cleanupCommand(context.Background(), home, "df", "-Pk", home)
	lines := strings.Split(s, "\n")
	if e != nil || len(lines) < 2 {
		return nil, nil
	}
	f := strings.Fields(lines[len(lines)-1])
	if len(f) < 5 {
		return nil, nil
	}
	total, e1 := strconv.ParseInt(f[1], 10, 64)
	free, e2 := strconv.ParseInt(f[3], 10, 64)
	if e1 != nil || e2 != nil || total <= 0 || free < 0 || free > total {
		return nil, nil
	}
	return observed(free * 1024), observed(total * 1024)
}

func (h cleanupHost) preview(ctx context.Context, tier int) ([]cleanupItem, int) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	h.active = h.activity(ctx)
	// A slow external inventory must not take away the folder scan's budget.
	var caches []cleanupItem
	var small int
	var wg sync.WaitGroup
	wg.Go(func() { caches, small = h.cachePreview(ctx, tier) })
	items := []cleanupItem{}
	for _, i := range groupBuildImages(h.docker(ctx)) {
		if i.Tier <= tier {
			items = append(items, i)
		}
	}
	var other []cleanupItem
	if tier >= 2 {
		other = append(other, h.worktrees(ctx)...)
		other = append(other, h.orphans(ctx)...)
	}
	if tier == 3 && h.tmp != "" {
		other = append(other, h.scratchGroup(ctx))
	}
	wg.Wait()
	items = append(items, caches...)
	return append(items, other...), small
}

// Estimate order cheaply before the full walk. Directory entry sizes and
// the first few files prioritize large caches without a second tree scan.
func cachePriority(path string) int64 {
	dir, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer dir.Close()
	var size int64
	if info, e := dir.Stat(); e == nil {
		size = info.Size()
	}
	entries, _ := dir.ReadDir(64)
	for _, entry := range entries {
		if info, e := entry.Info(); e == nil {
			size += info.Size()
		}
	}
	return size
}

func (h cleanupHost) cachePreview(ctx context.Context, tier int) ([]cleanupItem, int) {
	type target struct {
		kind, key string
		priority  int64
		order     int
	}
	var targets []target
	add := func(kind, key, rel string) {
		path := filepath.Join(h.home, rel)
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			return
		}
		var priority int64
		if e == nil && info.IsDir() && ctx.Err() == nil && h.allowed(path) {
			priority = cachePriority(path)
		}
		targets = append(targets, target{kind, key, priority, len(targets)})
	}
	add("go", "", ".cache/go-build")
	add("pnpm", "", ".local/share/pnpm/store")
	add("npm", "", ".npm/_cacache")
	root := filepath.Join(h.home, ".cache")
	if tier == 3 && h.allowed(root) {
		dirs, _ := os.ReadDir(root)
		for _, d := range dirs {
			if d.IsDir() && d.Name() != "go-build" && !strings.HasPrefix(d.Name(), ".") && !protectedName(d.Name()) {
				add("manual", d.Name(), filepath.Join(".cache", d.Name()))
			}
		}
	}
	sort.SliceStable(targets, func(i, j int) bool { return targets[i].priority > targets[j].priority })
	fixed := make([]cleanupItem, len(targets))
	var manual []cleanupItem
	small := 0
	for _, t := range targets {
		i := h.cache(ctx, t.kind, t.key)
		if i.Name == "" {
			continue
		}
		i.SizePending = i.Bytes == nil
		if t.kind != "manual" {
			fixed[t.order] = i
			continue
		}
		if i.Bytes != nil && *i.Bytes < 50_000_000 {
			small++
			continue
		}
		manual = append(manual, i)
	}
	sort.SliceStable(manual, func(i, j int) bool {
		a, b := manual[i].Bytes, manual[j].Bytes
		return a != nil && (b == nil || *a > *b)
	})
	var items []cleanupItem
	for _, i := range fixed {
		if i.Name != "" {
			items = append(items, i)
		}
	}
	return append(items, manual...), small
}

func (h cleanupHost) apply(ctx context.Context, old cleanupItem) (string, string) {
	var fresh cleanupItem
	switch old.kind {
	case "old-builds":
		return h.removeOldBuilds(ctx, old)
	case "go", "pnpm", "npm", "manual":
		fresh = h.cache(ctx, old.kind, old.key)
	case "build", "image", "volume":
		for _, item := range h.dockerItems(ctx, old.kind) {
			if item.ID == old.ID {
				fresh = item
				break
			}
		}
	case "tree":
		fresh = h.tree(ctx, old.key)
	case "orphan":
		fresh = h.orphan(ctx, old.key)
	}
	if fresh.ID == old.ID && !fresh.Eligible {
		return "skipped", fresh.Reason
	}
	if fresh.ID != old.ID || fresh.stamp == "" || fresh.stamp != old.stamp {
		return "skipped", "Item changed or is no longer available"
	}
	if ctx.Err() != nil {
		return "skipped", "Cleanup cancelled"
	}
	if h.automatic {
		free, total := h.space(h.home)
		if !autoSpaceAllows(fresh.Tier, free, total) {
			return "skipped", "Space target reached or measurement unavailable"
		}
	}
	if fresh.identity != nil {
		h.active = h.activity(ctx)
		if reason := h.useReason(ctx, fresh.identityPath, fresh.kind); reason != "" {
			return "skipped", reason
		}
	}
	if fresh.identity != nil && (old.identity == nil || !os.SameFile(fresh.identity, old.identity)) {
		return "skipped", "Folder changed"
	}
	if fresh.identity != nil {
		path := fresh.identityPath
		now, err := os.Lstat(path)
		if err != nil || !h.allowed(path) || !os.SameFile(fresh.identity, now) {
			return "skipped", "Folder changed"
		}
	}
	var err error
	switch fresh.kind {
	case "go":
		_, err = h.exec(ctx, h.home, "go", "clean", "-cache")
	case "npm":
		if h.active.npmReader {
			_, err = h.exec(ctx, h.home, "npm", "cache", "verify", "--cache", filepath.Join(h.home, ".npm"))
		} else {
			_, err = h.exec(ctx, h.home, "npm", "cache", "clean", "--force", "--cache", filepath.Join(h.home, ".npm"))
		}
	case "pnpm":
		_, err = h.exec(ctx, h.home, "pnpm", "--store-dir", filepath.Join(h.home, ".local/share/pnpm/store"), "store", "prune")
	case "manual":
		root, e := os.OpenRoot(filepath.Join(h.home, ".cache"))
		if e != nil {
			return "skipped", "Folder unavailable"
		}
		defer root.Close()
		current, e := root.Lstat(fresh.key)
		if e != nil || !os.SameFile(current, fresh.identity) {
			return "skipped", "Folder changed"
		}
		err = root.RemoveAll(fresh.key)
	case "tree":
		_, err = h.git(ctx, fresh.repo, "worktree", "remove", "--", fresh.key)
	case "orphan":
		if h.terminate(ctx, fresh) {
			return "stopped", "Sent SIGTERM to the verified process"
		}
		return "skipped", "Process changed, safe signalling unavailable or exit unconfirmed"
	case "build":
		_, err = h.dockerCommand(ctx, "builder", "prune", "--builder", "default", "--force")
	case "image":
		_, err = h.dockerCommand(ctx, "image", "rm", "--no-prune", fresh.key)
	case "volume":
		_, err = h.dockerCommand(ctx, "volume", "rm", fresh.key)
	default:
		return "skipped", "Unknown item"
	}
	if err != nil {
		return "skipped", "Tool refused or could not complete the operation"
	}
	return "removed", ""
}

func protectedName(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "box", "ssh", "config", ".git", ".hg", ".svn", ".env", ".config", ".ssh", ".stfolder", "cookies", "local state", "login data", "key4.db", "logins.json":
		return true
	}
	for _, word := range []string{"boxdeck", "tailscale", "syncthing", "claude", "codex", "t3", "profile", "browser", "chrome", "chromium", "firefox", "brave", "safari", "keyring", "credential"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// Refuse aliases at every component, including a symlinked cache parent.
func (h cleanupHost) allowed(path string) bool {
	if !filepath.IsAbs(path) || !pathWithin(h.home, path) || path == h.home {
		return false
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil || real != path {
		return false
	}
	rel, _ := filepath.Rel(h.home, path)
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if protectedName(part) {
			return false
		}
	}
	return true
}

func (h cleanupHost) cache(ctx context.Context, kind, key string) cleanupItem {
	var name, rel, why string
	tier := 1
	switch kind {
	case "go":
		name, rel, why = "Go build cache", ".cache/go-build", "Go rebuilds compiled packages from source."
	case "npm":
		name, rel, why = "npm cache", ".npm/_cacache", "npm can download package archives again."
	case "pnpm":
		name, rel, why = "Unused pnpm packages", ".local/share/pnpm/store", "pnpm prunes unused store entries. Size is the store total."
	case "manual":
		if filepath.Base(key) != key || strings.HasPrefix(key, ".") || protectedName(key) {
			return cleanupItem{}
		}
		tier = 3
		name, rel, why = key, filepath.Join(".cache", key), "Unknown cache folder. Inspect its contents before confirming permanent deletion."
	default:
		return cleanupItem{}
	}
	path := filepath.Join(h.home, rel)
	i := candidate(kind, key, name, why, tier)

	if _, e := os.Lstat(path); os.IsNotExist(e) {
		return cleanupItem{}
	}
	if !h.allowed(path) {
		i.block("Protected folder or symlink")
		return i
	}
	if kind == "manual" {
		for _, marker := range []string{".rustc_info.json", "archive-v0", "pyvenv.cfg"} {
			if _, e := os.Lstat(filepath.Join(path, marker)); e == nil {
				switch marker {
				case ".rustc_info.json":
					i.Why = "Looks like Rust build output. Check that it contains no work to keep."
				case "archive-v0":
					i.Why = "Looks like a Python package archive. Other environments may depend on it."
				case "pyvenv.cfg":
					i.Why = "Looks like a Python environment. Check for local changes before deleting it."
				}
				break
			}
		}
	}
	for parent := filepath.Dir(path); pathWithin(h.home, parent); parent = filepath.Dir(parent) {
		for _, marker := range []string{".git", ".stfolder"} {
			if _, e := os.Lstat(filepath.Join(parent, marker)); !os.IsNotExist(e) {
				i.block("Inside a repository or synced folder")
				return i
			}
		}
		if parent == h.home {
			break
		}
	}
	if why := h.useReason(ctx, path, kind); why != "" {
		i.block(why)
		if h.active == nil {
			return i
		}
	}
	reason := i.Reason
	h.measure(ctx, path, &i)
	if reason != "" {
		i.block(reason)
	}
	return i
}

var errRecent = fmt.Errorf("recent file")

func cleanupMarker(marker string, dir bool) bool {
	switch marker {
	case ".git", ".svn", ".hg", ".stfolder", ".ssh", ".config", ".claude", ".codex", ".t3", "cookies", "login data", "local state", "key4.db", "logins.json", "agent-browser-profiles":
		return true
	}
	if dir {
		for _, word := range []string{"profile", "boxdeck", "syncthing", "tailscale", ".claude-", ".codex-"} {
			if strings.Contains(marker, word) {
				return true
			}
		}
	}
	return false
}

// Check age in every folder. Package tools own their contents, so pin only
// the directory identity there. Manual and Git items need a full fingerprint.
func (h cleanupHost) measure(ctx context.Context, path string, i *cleanupItem) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	managed := i.kind == "go" || i.kind == "pnpm" || i.kind == "npm"
	sum := sha256.New()
	var size, last int64
	complete := true
	root, e := os.Stat(path)
	if e != nil || !root.IsDir() {
		i.block("Folder unavailable")
		return
	}
	parent, e := os.Stat(filepath.Dir(path))
	if e != nil || !sameCleanupDevice(root, parent) {
		i.block("Cannot verify filesystem boundary")
		return
	}
	i.identity = root
	i.identityPath = path
	err := filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			if managed {
				return nil
			}
			if i.kind == "tree" {
				if real, e := filepath.EvalSymlinks(p); e == nil && pathWithin(path, real) && h.allowed(real) {
					fmt.Fprintf(sum, "link %q %q\n", p, real)
					return nil
				}
			}
			i.block("Contains a symlink")
			return nil
		}
		marker := strings.ToLower(d.Name())
		sensitive := cleanupMarker(marker, d.IsDir())
		if p != path && sensitive && !(i.kind == "tree" && p == filepath.Join(path, ".git") && d.Type().IsRegular()) {
			complete = false
			i.block("Contains protected data or a symlink")
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		stat, err := d.Info()
		if err != nil {
			return err
		}
		if !sameCleanupDevice(root, stat) || !stat.IsDir() && !stat.Mode().IsRegular() {
			return fmt.Errorf("unsupported file")
		}
		if stat.Mode().IsRegular() && time.Since(stat.ModTime()) < 24*time.Hour {
			if i.kind == "tree" || h.active == nil {
				return errRecent
			}
			if i.Eligible {
				i.block("In use: file changed within 24 hours")
			}
		}
		if !managed {
			fmt.Fprintf(sum, "%q %d %d %d %d\n", p, cleanupInode(stat), stat.Size(), stat.ModTime().UnixNano(), stat.Mode())
		}
		size += stat.Size()
		last = max(last, stat.ModTime().UnixMilli())
		if stat.Mode().IsRegular() {
			last = max(last, cleanupAccess(stat))
		}
		return nil
	})
	if err != nil {
		if err == errRecent {
			i.block("In use: file changed within 24 hours")
		} else {
			i.block("Not measured: could not verify every file in time")
		}
		return
	}
	i.LastUsed = &last
	if complete {
		i.Bytes = &size
		if managed {
			i.stamp = fingerprint(path, cleanupInode(root))
		} else {
			i.stamp = fmt.Sprintf("%x", sum.Sum(nil))
		}
	}
}
