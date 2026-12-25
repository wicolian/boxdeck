package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const cleanupPrefix = "/api/mind/cleanup/"

type cleanupItem struct {
	ButtonOnly  bool          `json:"buttonOnly,omitempty"`
	SizePending bool          `json:"sizePending,omitempty"`
	Members     []cleanupItem `json:"members,omitempty"`
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Bytes       *int64        `json:"bytes"`
	Why         string        `json:"why"`
	Tier        int           `json:"tier"`
	LastUsed    *int64        `json:"lastUsed"`
	Eligible    bool          `json:"eligible"`
	Reason      string        `json:"reason"`

	// None of these fields can be supplied by a client.
	kind, key, stamp, repo string
	keepTags               []string
	identity               os.FileInfo
	identityPath           string
}

func fingerprint(parts ...any) string {
	b, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func candidate(kind, key, name, why string, tier int) cleanupItem {
	return cleanupItem{ID: fingerprint(kind, key)[:24], kind: kind, key: key, Name: name, Why: why, Tier: tier, Eligible: true}
}
func (i *cleanupItem) block(reason string) { i.Eligible = false; i.Reason = reason }

type cleanupPreview struct {
	SmallCacheCount int           `json:"smallCacheCount"`
	ID              string        `json:"id"`
	T               int64         `json:"t"`
	Expires         int64         `json:"expiresAt"`
	Machine         string        `json:"machine"`
	Free            *int64        `json:"freeBytes"`
	Total           *int64        `json:"totalBytes"`
	Items           []cleanupItem `json:"items"`
	session         string
}
type cleanupResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}
type cleanupRun struct {
	ID     string          `json:"id"`
	At     int64           `json:"at"`
	Source string          `json:"source"`
	Dry    bool            `json:"dryRun"`
	Before *int64          `json:"freeBefore"`
	After  *int64          `json:"freeAfter"`
	Freed  *int64          `json:"freedBytes"`
	Items  []cleanupResult `json:"items"`
}
type cleanupState struct {
	Enabled  bool         `json:"enabled"`
	LastDry  int64        `json:"lastDry"`
	LastAuto int64        `json:"lastAuto"`
	Runs     []cleanupRun `json:"runs"`
}

type cleanupManager struct {
	mu        sync.Mutex
	busy      sync.Mutex
	state     cleanupState
	statePath string
	previews  []cleanupPreview
	host      cleanupHost
}

func newCleanup(a *app) *cleanupManager {
	c := &cleanupManager{statePath: filepath.Join(a.cfg.home, ".local", "share", "boxdeck", "cleanup.json"),
		host: cleanupHost{proc: "/proc", home: a.cfg.home, roots: a.cfg.RepoRoots, mind: a.mind, exec: cleanupCommand, space: cleanupSpace}}
	c.state.Runs = []cleanupRun{}
	var saved cleanupState
	if b, e := os.ReadFile(c.statePath); e == nil && json.Unmarshal(b, &saved) == nil && saved.Runs != nil {
		c.state = saved
		for _, run := range saved.Runs {
			if run.Dry && run.Source == "auto" {
				c.state.LastDry = max(c.state.LastDry, run.At)
				break
			}
		}
	}
	return c
}

func (c *cleanupManager) save(s cleanupState) bool {
	b, err := json.Marshal(s)
	if err != nil || os.MkdirAll(filepath.Dir(c.statePath), 0700) != nil || atomicEditWrite(c.statePath, b, 0600) != nil {
		return false
	}
	c.state = s
	return true
}

func cleanupDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		jsonReply(w, 400, object{"error": "Invalid cleanup request"})
		return false
	}
	return true
}

func (a *app) cleanupAPI(w http.ResponseWriter, r *http.Request) {
	_, tvErr := r.Cookie("boxdeck_tv")
	if !a.ownerCookie(r) || tvErr == nil || r.Header.Get("Authorization") != "" || r.Header.Get("Upgrade") != "" || !sameOrigin(r) || r.URL.RawQuery != "" {
		jsonReply(w, 403, object{"error": "Use a signed-in owner browser"})
		return
	}
	c := a.cleanup
	var session string
	if id := webSessionID(r); id != "" {
		session = fingerprint("web", id)
	} else {
		cookie, _ := r.Cookie("boxdeck")
		session = fingerprint(cookie.Value)
	}
	action := strings.TrimPrefix(r.URL.Path, cleanupPrefix)
	if a.mind.demo {
		jsonReply(w, 403, object{"error": "Cleanup is unavailable in demo mode"})
		return
	}
	if action == "history" || (action == "auto" && r.Method == "GET") {
		if !requireMethod(w, r, "GET") {
			return
		}
		c.mu.Lock()
		s := c.state
		c.mu.Unlock()
		if action == "auto" {
			jsonReply(w, 200, object{"enabled": s.Enabled})
		} else {
			jsonReply(w, 200, object{"runs": s.Runs})
		}
		return
	}

	if !c.busy.TryLock() {
		jsonReply(w, 409, object{"error": "Cleanup is already in progress"})
		return
	}
	defer c.busy.Unlock()
	switch action {
	case "auto":
		if !requireMethod(w, r, "PUT") {
			return
		}
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if !cleanupDecode(w, r, &req) {
			return
		}
		if req.Enabled == nil {
			jsonReply(w, 400, object{"error": "Choose whether to enable automatic cleanup"})
			return
		}
		c.mu.Lock()
		s := c.state
		s.Enabled = *req.Enabled
		ok := c.save(s)
		c.mu.Unlock()
		if !ok {
			jsonReply(w, 500, object{"error": "Could not save setting"})
			return
		}
		jsonReply(w, 200, object{"enabled": s.Enabled})
	case "preview":
		if !requireMethod(w, r, "GET") {
			return
		}
		items, small := c.host.preview(r.Context(), 3)
		if r.Context().Err() != nil {
			return
		}
		free, total := c.host.space(c.host.home)
		now := time.Now()
		p := cleanupPreview{ID: rand.Text(), T: now.UnixMilli(), Expires: now.Add(5 * time.Minute).UnixMilli(),
			Machine: a.cfg.Host, Free: free, Total: total, Items: items, SmallCacheCount: small, session: session}
		c.previews = append(c.previews, p)
		if len(c.previews) > 8 {
			c.previews = slices.Clone(c.previews[len(c.previews)-8:])
		}
		jsonReply(w, 200, p)
	case "run":
		if !requireMethod(w, r, "POST") {
			return
		}
		var req struct {
			Preview string   `json:"previewId"`
			IDs     []string `json:"itemIds"`
			Confirm string   `json:"confirmId"`
		}
		if !cleanupDecode(w, r, &req) {
			return
		}
		n := slices.IndexFunc(c.previews, func(p cleanupPreview) bool {
			return p.ID == req.Preview && p.session == session && p.Expires > time.Now().UnixMilli()
		})
		if n < 0 {
			jsonReply(w, 409, object{"error": "Get a fresh preview"})
			return
		}
		p := c.previews[n]
		wanted := map[string]bool{}
		for _, id := range req.IDs {
			wanted[id] = true
		}
		var chosen []cleanupItem
		var selectable []cleanupItem
		for _, item := range p.Items {
			if item.kind == "scratch" {
				continue
			}
			if len(item.Members) > 0 && !item.ButtonOnly {
				selectable = append(selectable, item.Members...)
			} else {
				selectable = append(selectable, item)
			}
		}
		for _, i := range selectable {
			if !wanted[i.ID] {
				continue
			}
			if i.Tier == 3 && (len(req.IDs) != 1 || req.Confirm != i.ID) {
				jsonReply(w, 400, object{"error": "Confirm this item separately"})
				return
			}
			chosen = append(chosen, i)
		}
		if len(chosen) == 0 || len(chosen) != len(req.IDs) {
			jsonReply(w, 400, object{"error": "Choose items from the preview"})
			return
		}
		c.previews = slices.Delete(c.previews, n, n+1)
		result, ok := a.runCleanup(chosen, "button", false)
		if !ok {
			jsonReply(w, 500, object{"error": "Could not persist cleanup history", "run": result})
			return
		}
		jsonReply(w, 200, result)
	default:
		http.NotFound(w, r)
	}
}

func cleanupTier(free, total *int64) int {
	if free == nil || total == nil || *total <= 0 {
		return 0
	}
	if float64(*free)/float64(*total) < 0.05 {
		return 2
	}
	if float64(*free)/float64(*total) < 0.10 {
		return 1
	}
	return 0
}

// Reserve the automatic slot durably before the first action. A restart
// cannot run a second cleanup during the same hour.
func (a *app) checkCleanup() {
	c := a.cleanup
	if !c.busy.TryLock() {
		return
	}
	defer c.busy.Unlock()
	now := time.Now()
	c.mu.Lock()
	s := c.state
	c.mu.Unlock()
	if now.Sub(time.UnixMilli(s.LastAuto)) < time.Hour {
		return
	}
	if !s.Enabled && (now.Sub(time.UnixMilli(s.LastDry)) < 24*time.Hour || c.host.highPressure()) {
		return
	}
	tier := cleanupTier(c.host.space(c.host.home))
	if tier == 0 {
		return
	}
	host := c.host
	host.automatic = true
	items, _ := host.preview(a.ctx, tier)
	if a.ctx.Err() != nil {
		return
	}
	s.LastAuto = time.Now().UnixMilli()
	if !s.Enabled {
		s.LastDry = s.LastAuto
	}
	c.mu.Lock()
	ok := c.save(s)
	c.mu.Unlock()
	if ok {
		a.runCleanup(items, "auto", !s.Enabled)
	}
}
func autoSpaceAllows(tier int, free, total *int64) bool {
	if free == nil || total == nil || *total <= 0 || tier < 1 || tier > 2 {
		return false
	}
	if tier == 2 {
		return cleanupTier(free, total) == 2
	}
	return float64(*free)/float64(*total) < 0.15
}

func (a *app) watchCleanup() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.checkCleanup()
		}
	}
}

func (a *app) runCleanup(items []cleanupItem, source string, dry bool) (cleanupRun, bool) {
	c := a.cleanup
	before, _ := c.host.space(c.host.home)
	run := cleanupRun{ID: rand.Text(), At: time.Now().UnixMilli(), Source: source, Dry: dry, Before: before, Items: []cleanupResult{}}
	changed := false
	host := c.host
	host.automatic = source == "auto"
	stopped := false
	for _, item := range items {
		result := cleanupResult{item.ID, item.Name, "skipped", item.Reason}
		free, total := c.host.space(c.host.home)
		switch {
		case host.automatic && item.ButtonOnly:
			result.Reason = "Requires a manual selection"
		case !item.Eligible:
		case a.ctx.Err() != nil:
			result.Reason = "Server is stopping"
		case host.automatic && (stopped || !autoSpaceAllows(item.Tier, free, total)):
			stopped = true
			result.Reason = "Space target reached or measurement unavailable"
		case dry:
			result.Status = "wouldRemove"
		default:
			result.Status, result.Reason = host.apply(a.ctx, item)
			if result.Status != "skipped" {
				changed = true
			}
		}
		run.Items = append(run.Items, result)
	}
	run.After, _ = c.host.space(c.host.home)
	if run.Before != nil && run.After != nil {
		delta := max(int64(0), *run.After-*run.Before)
		if !changed {
			delta = 0
		}
		run.Freed = &delta
	}
	c.mu.Lock()
	s := c.state
	s.Runs = append([]cleanupRun{run}, s.Runs[:min(99, len(s.Runs))]...)
	ok := c.save(s)
	c.mu.Unlock()
	if changed {
		title := "Cleanup finished on " + a.cfg.Host
		if run.Freed != nil {
			title = fmt.Sprintf("Freed %.2f GB on %s", float64(*run.Freed)/1e9, a.cfg.Host)
		}
		a.alerts.raise(Alert{Rule: "cleanup", Subject: run.ID, Box: a.cfg.Host, Title: title, Body: "See cleanup history for the items removed.", Severity: "info"})
	}
	return run, ok
}
