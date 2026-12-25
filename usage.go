package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type tokenTotals struct {
	In         int64 `json:"in"`
	CachedIn   int64 `json:"cachedIn"`
	CacheWrite int64 `json:"cacheWrite"`
	Out        int64 `json:"out"`
}

func (t tokenTotals) plus(other tokenTotals) tokenTotals {
	t.In += other.In
	t.CachedIn += other.CachedIn
	t.CacheWrite += other.CacheWrite
	t.Out += other.Out
	return t
}

func (t *tokenTotals) add(other tokenTotals) {
	t.In += other.In
	t.CachedIn += other.CachedIn
	t.CacheWrite += other.CacheWrite
	t.Out += other.Out
}

type usageEvent struct {
	// ID is the Claude message id. A forked or resumed session copies earlier messages
	// into its own file, so the same id can appear in more than one file.
	ID        string      `json:"id,omitempty"`
	Model     string      `json:"model"`
	Timestamp time.Time   `json:"timestamp"`
	Tokens    tokenTotals `json:"tokens"`
}

type usageFile struct {
	last    time.Time
	packed  string
	ModTime int64        `json:"mtime,omitempty"`
	Cursor  *usageCursor `json:"cursor,omitempty"`

	Provider   string       `json:"provider"`
	Size       int64        `json:"size"`
	Offset     int64        `json:"offset"`
	Events     []usageEvent `json:"events"`
	CodexQuota codexQuota   `json:"codexQuota,omitempty"`
	QuotaAt    time.Time    `json:"quotaAt,omitempty"`
}

type usageModelDay struct {
	Tokens   tokenTotals `json:"tokens"`
	CostUSD  float64     `json:"costUsd"`
	PriceSet bool        `json:"priceSet"`
}

type usageDay struct {
	Provider string                   `json:"provider"`
	Day      string                   `json:"day"`
	Tokens   tokenTotals              `json:"tokens"`
	CostUSD  float64                  `json:"costUsd"`
	Sessions int                      `json:"sessions"`
	Models   map[string]usageModelDay `json:"models"`
}

type quotaWindow struct {
	Pct      float64 `json:"pct"`
	ResetsAt string  `json:"resetsAt"`
}

type codexQuota struct {
	Primary   quotaWindow `json:"primary"`
	Secondary quotaWindow `json:"secondary"`
	Present   bool        `json:"present"`
}

type claudeQuotaState struct {
	FiveHour  quotaWindow  `json:"fiveHour"`
	SevenDay  quotaWindow  `json:"sevenDay"`
	Opus      *quotaWindow `json:"opus"`
	Sonnet    *quotaWindow `json:"sonnet"`
	SampledAt time.Time    `json:"sampledAt"`
	Error     string       `json:"error,omitempty"`
	Present   bool         `json:"present"`
}

type quotaSample struct {
	Provider string    `json:"provider"`
	Window   string    `json:"window"`
	Pct      float64   `json:"pct"`
	ResetsAt string    `json:"resetsAt"`
	At       time.Time `json:"at"`
}

type usageStore struct {
	dirty   bool
	indexed bool
	compact bool

	Limits       map[string]limitSample `json:"limits,omitempty"`
	Version      int                    `json:"version"`
	UpdatedAt    time.Time              `json:"updatedAt"`
	Files        map[string]usageFile   `json:"files,omitempty"`
	Days         map[string]usageDay    `json:"days"`
	CodexQuota   codexQuota             `json:"codexQuota"`
	CodexQuotaAt time.Time              `json:"codexQuotaAt,omitempty"`
	ClaudeQuota  claudeQuotaState       `json:"claudeQuota"`
	QuotaHistory []quotaSample          `json:"quotaHistory"`
}

type claudeQuotaResponse struct {
	FiveHour quotaWindowResponse  `json:"five_hour"`
	SevenDay quotaWindowResponse  `json:"seven_day"`
	Opus     *quotaWindowResponse `json:"seven_day_opus"`
	Sonnet   *quotaWindowResponse `json:"seven_day_sonnet"`
}

type quotaWindowResponse struct {
	Pct      float64
	ResetsAt string
}

func (q *quotaWindowResponse) UnmarshalJSON(b []byte) error {
	var raw struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    string  `json:"resets_at"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	q.Pct = raw.Utilization
	q.ResetsAt = raw.ResetsAt
	return nil
}

type usageModelResponse struct {
	Tokens   tokenTotals `json:"tokens"`
	CostUSD  float64     `json:"costUsd"`
	PriceSet bool        `json:"priceSet"`
}

type usageDayResponse struct {
	Day     string                        `json:"day"`
	Tokens  tokenTotals                   `json:"tokens"`
	CostUSD float64                       `json:"costUsd"`
	Models  map[string]usageModelResponse `json:"models"`
}

type usageSummary struct {
	Tokens  tokenTotals `json:"tokens"`
	CostUSD float64     `json:"costUsd"`
}

type usageQuota struct {
	FiveHour  *quotaWindow            `json:"fiveHour"`
	SevenDay  *quotaWindow            `json:"sevenDay"`
	Models    map[string]*quotaWindow `json:"models"`
	SampledAt string                  `json:"sampledAt"`
	Error     string                  `json:"error,omitempty"`
}

type usageProviderResponse struct {
	Quota    *usageQuota        `json:"quota"`
	Today    usageSummary       `json:"today"`
	LocalDay string             `json:"localDay"`
	Days     []usageDayResponse `json:"days"`
	Sessions int                `json:"sessions"`
}

type usageResponse struct {
	Providers map[string]usageProviderResponse `json:"providers"`
	Device    string                           `json:"device"`
	UpdatedAt string                           `json:"updatedAt"`
}

type usageService struct {
	saveMu    sync.Mutex
	stopped   bool
	lastSave  time.Time
	runCtx    context.Context
	cfg       config
	path      string
	mu        sync.RWMutex
	store     usageStore
	scanning  atomic.Bool
	lastWatch atomic.Int64
	lastScan  atomic.Int64
	homes     []accountHome
	client    *http.Client
	now       func() time.Time
	started   atomic.Bool
}

func newUsageService(cfg config) *usageService {
	if cfg.Host != "" {
		configuredDevice = cfg.Host
	}
	path := filepath.Join(cfg.home, ".local", "share", "boxdeck", "usage.json")
	store, err := loadUsageStore(path)
	if err != nil {
		store = emptyUsageStore()
	}
	return &usageService{cfg: cfg, homes: accountHomes(cfg), path: path, store: store, client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, now: time.Now}
}

func emptyUsageStore() usageStore {
	return usageStore{Version: usageStoreVersion, Files: map[string]usageFile{}, Days: map[string]usageDay{}}
}

func (s *usageService) start(ctx context.Context) {
	s.removeAbandonedSaves()
	if ctx.Err() != nil {
		return
	}
	s.runCtx = ctx
	s.started.Store(true)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		s.ensureScan(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				lastWatch := time.Unix(0, s.lastWatch.Load())
				interval := 10 * time.Minute
				if !lastWatch.IsZero() && time.Since(lastWatch) < 2*time.Minute {
					interval = time.Minute
				}
				lastScan := time.Unix(0, s.lastScan.Load())
				if lastScan.IsZero() || time.Since(lastScan) >= interval {
					s.ensureScan(ctx)
				}
			}
		}
	}()
}

func (s *usageService) ensureScan(ctx context.Context) {
	if !s.scanning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.scanning.Store(false)
		_ = s.scan(ctx)
	}()
}

// usageSnapshotScanGap is the shortest time between scans that a snapshot request can
// trigger. The alert loop and the menu bar ask every few seconds; the ticker handles the
// minute cadence while someone is watching.
const usageSnapshotScanGap = 30 * time.Second

func (s *usageService) snapshot(ctx context.Context, days int) usageResponse {
	s.lastWatch.Store(s.now().UnixNano())
	if s.started.Load() {
		lastScan := time.Unix(0, s.lastScan.Load())
		if s.lastScan.Load() == 0 || s.now().Sub(lastScan) >= usageSnapshotScanGap {
			if s.runCtx != nil {
				ctx = s.runCtx
			}
			s.ensureScan(ctx)
		}
	}
	s.mu.RLock()
	store := s.store
	s.mu.RUnlock()
	if days < 1 {
		days = 1
	}
	if days > 30 {
		days = 30
	}
	return snapshotFromStore(store, days, s.now())
}

// cloneUsageStore copies the maps and slices that a scan rewrites or a snapshot reads. The
// per file event slices are shared: parseUsageFile builds each one once and nothing appends
// to it afterwards, and copying 100k events through JSON on every five second poll is what
// used to keep the server busy.
func cloneUsageStore(store usageStore) usageStore {
	copy := store
	copy.Files = make(map[string]usageFile, len(store.Files))
	for key, file := range store.Files {
		copy.Files[key] = file
	}
	copy.Days = make(map[string]usageDay, len(store.Days))
	for key, day := range store.Days {
		if day.Models != nil {
			models := make(map[string]usageModelDay, len(day.Models))
			for model, row := range day.Models {
				models[model] = row
			}
			day.Models = models
		}
		copy.Days[key] = day
	}
	copy.QuotaHistory = append([]quotaSample(nil), store.QuotaHistory...)
	if store.ClaudeQuota.Opus != nil {
		opus := *store.ClaudeQuota.Opus
		copy.ClaudeQuota.Opus = &opus
	}
	if store.ClaudeQuota.Sonnet != nil {
		sonnet := *store.ClaudeQuota.Sonnet
		copy.ClaudeQuota.Sonnet = &sonnet
	}
	return copy
}

func (s *usageService) scan(ctx context.Context) error {
	s.mu.RLock()
	store := cloneUsageStore(s.store)
	s.mu.RUnlock()
	now := s.now()
	store.compact = true
	s.pollLimits(ctx, &store, now)
	s.mu.Lock()
	s.store.Limits = store.Limits
	s.mu.Unlock()
	if err := scanAccounts(ctx, &store, s.homes, s.cfg.Pricing, now); err != nil {
		return err
	}
	store.UpdatedAt = now.UTC()
	pruneStore(&store, now)
	if store.dirty || now.Sub(s.lastSave) >= 5*time.Minute {
		if err := s.save(ctx, store); err != nil {
			return err
		}
		s.lastSave = now
	}
	s.mu.Lock()
	s.store = store
	s.lastScan.Store(now.UnixNano())
	s.mu.Unlock()
	return nil
}

func codexRoot(home string) string {
	if root := os.Getenv("CODEX_HOME"); root != "" {
		return root
	}
	return filepath.Join(home, ".codex")
}

// usageStoreVersion 2 stores Claude message ids. An older store is parsed again from the
// session files. Its day totals are kept until that first scan replaces them.
const usageStoreVersion = 2

func loadUsageStore(path string) (usageStore, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return emptyUsageStore(), nil
		}
		return usageStore{}, err
	}
	defer f.Close()
	store, err := readUsageJSON(f)
	if err != nil {
		return usageStore{}, err
	}
	if store.Version < usageStoreVersion {
		fresh := emptyUsageStore()
		fresh.ClaudeQuota = store.ClaudeQuota
		if store.Days != nil {
			fresh.Days = store.Days
		}
		fresh.QuotaHistory = store.QuotaHistory
		return fresh, nil
	}
	if store.Files == nil {
		store.Files = map[string]usageFile{}
	}
	if store.Days == nil {
		store.Days = map[string]usageDay{}
	}
	return store, nil
}

// Allow an atomic replacement already in progress to finish. Scans still
// reading logs cannot start a new write after this barrier.
func (s *usageService) stop() {
	s.saveMu.Lock()
	s.stopped = true
	s.saveMu.Unlock()
}

func (s *usageService) save(ctx context.Context, store usageStore) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.stopped || ctx.Err() != nil {
		return context.Canceled
	}
	return saveUsageStore(s.path, store)
}

func (s *usageService) removeAbandonedSaves() {
	dir := filepath.Dir(s.path)
	if real, e := filepath.EvalSymlinks(dir); e != nil || real != dir {
		return
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return
	}
	defer root.Close()
	names, e := fs.ReadDir(root.FS(), ".")
	if e != nil {
		return
	}
	cutoff := s.now().Add(-10 * time.Minute)
	for _, entry := range names {
		name := entry.Name()
		if ok, _ := filepath.Match(".usage-*.tmp", name); !ok {
			continue
		}
		info, e := root.Lstat(name)
		if e != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if e = root.Remove(name); e != nil && !os.IsNotExist(e) {
			log.Print("usage: could not remove an abandoned save")
		}
	}
}

func saveUsageStore(path string, store usageStore) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".usage-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := writeUsageJSON(tmp, store); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func scanUsageRoots(claudeRoot, codexRootPath string, pricing pricingConfig, now time.Time) (usageStore, error) {
	store := emptyUsageStore()
	if err := scanStoreRoots(context.Background(), &store, claudeRoot, codexRootPath, pricing, now); err != nil {
		return usageStore{}, err
	}
	return store, nil
}

func scanStoreRoots(ctx context.Context, store *usageStore, claudeRoot, codexRootPath string, pricing pricingConfig, now time.Time) error {
	return scanAccounts(ctx, store, []accountHome{{Path: claudeRoot, Provider: "claude"}, {Path: codexRootPath, Provider: "codex"}}, pricing, now)
}
func scanAccounts(ctx context.Context, store *usageStore, homes []accountHome, pricing pricingConfig, now time.Time) error {
	if store.Files == nil {
		store.Files = map[string]usageFile{}
	}
	store.dirty = !store.indexed
	seen := map[string]bool{}
	walk := func(root, provider string) error {
		return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				if entry != nil && entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if entry.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return nil
			}
			key := filepath.Clean(path)
			seen[key] = true
			previous, ok := store.Files[key]
			if ok && previous.Size == info.Size() && previous.Offset == info.Size() && (previous.ModTime == 0 || previous.ModTime == info.ModTime().UnixNano()) {
				if previous.ModTime == 0 {
					previous.ModTime = info.ModTime().UnixNano()
					store.Files[key] = previous
				}
				return nil
			}
			updated, err := parseUsageFile(key, provider, previous, info.Size())
			if err != nil {
				// One unreadable file must not stop the scan or force a full reparse of every
				// other file on the next tick. Record it at its current size so it is retried
				// only when it changes.
				log.Printf("usage: skip %s: %v", key, err)
				updated = usageFile{Provider: provider, Events: []usageEvent{}}
			}
			store.dirty = true
			updated.ModTime = info.ModTime().UnixNano()
			updated.updateLast()
			if store.compact {
				updated.pack()
			}
			updated.Size = info.Size()
			updated.Offset = info.Size()
			store.Files[key] = updated
			return nil
		})
	}
	for _, h := range homes {
		root := h.Path
		if h.Provider == "codex" {
			root = filepath.Join(root, "sessions")
		}
		if err := walk(root, h.Provider); err != nil {
			return err
		}
	}
	for path := range store.Files {
		if !seen[path] {
			store.dirty = true
			delete(store.Files, path)
		}
	}
	if store.dirty {
		rebuildDays(store, pricing, now)
		store.indexed = true
	} else {
		store.refreshCodexQuota(now)
	}
	return nil
}

func parseUsageFile(path, provider string, previous usageFile, size int64) (usageFile, error) {
	file := usageFile{Provider: provider, Events: []usageEvent{}}
	f, err := os.Open(path)
	if err != nil {
		return file, err
	}
	defer f.Close()
	// Bound this read to the observed size. Bytes appended concurrently
	// belong to the next scan. Keep the existing per-file ceiling.
	end := min(size, int64(128<<20))
	var start int64
	var cursor usageCursor
	if previous.Provider == provider && previous.Offset > 0 && size > previous.Offset && previous.Cursor != nil && previous.Offset < end && usageBoundary(f, previous.Offset) == previous.Cursor.Boundary && previous.Cursor.Boundary != "" {
		start = previous.Offset
		cursor = *previous.Cursor
	} else {
		previous = usageFile{}
	}
	cursor.Boundary = usageBoundary(f, end)
	file.Cursor = &cursor
	scanner := newLineScanner(io.NewSectionReader(f, start, end-start), 8<<20)
	if provider == "claude" {
		messages := map[string]usageEvent{}
		anonymous := 0
		for event := range previous.events {
			id := event.ID
			if id == "" {
				anonymous++
				id = fmt.Sprintf("anonymous-%d", anonymous)
			}
			messages[id] = event
		}
		for scanner.Scan() {
			var raw map[string]json.RawMessage
			if json.Unmarshal(scanner.Bytes(), &raw) != nil {
				continue
			}
			var typ string
			_ = json.Unmarshal(raw["type"], &typ)
			if typ != "assistant" {
				continue
			}
			var message struct {
				ID        string          `json:"id"`
				Model     string          `json:"model"`
				Usage     json.RawMessage `json:"usage"`
				Timestamp string          `json:"timestamp"`
			}
			if json.Unmarshal(raw["message"], &message) != nil {
				continue
			}
			if message.Usage == nil {
				continue
			}
			var usage struct {
				In         int64 `json:"input_tokens"`
				CachedIn   int64 `json:"cache_read_input_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
				Out        int64 `json:"output_tokens"`
			}
			if json.Unmarshal(message.Usage, &usage) != nil {
				continue
			}
			stamp := message.Timestamp
			if stamp == "" {
				_ = json.Unmarshal(raw["timestamp"], &stamp)
			}
			when, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				continue
			}
			id := message.ID
			if id == "" {
				anonymous++
				id = fmt.Sprintf("anonymous-%d", anonymous)
			}
			messages[id] = usageEvent{ID: message.ID, Model: cleanModel(message.Model), Timestamp: when, Tokens: tokenTotals{In: usage.In, CachedIn: usage.CachedIn, CacheWrite: usage.CacheWrite, Out: usage.Out}}
		}
		if err := scanner.Err(); err != nil {
			return file, err
		}
		for _, event := range messages {
			file.Events = append(file.Events, event)
		}
	} else {
		model, tier, prevTotal := cursor.Model, cursor.Tier, cursor.Total
		turns := map[string]tokenTotals{}
		for _, event := range previous.Events {
			turns[event.Model] = event.Tokens
		}
		latestAt, latestQuota := previous.QuotaAt, previous.CodexQuota
		for scanner.Scan() {
			var raw struct {
				Timestamp string          `json:"timestamp"`
				Type      string          `json:"type"`
				Payload   json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(scanner.Bytes(), &raw) != nil {
				continue
			}
			var payload struct {
				Model       string `json:"model"`
				ServiceTier string `json:"service_tier"`
				Type        string `json:"type"`
				// Codex records the tier once per thread, in a thread settings event.
				ThreadSettings struct {
					ServiceTier string `json:"service_tier"`
					Model       string `json:"model"`
				} `json:"thread_settings"`
				Info struct {
					Total struct {
						In         int64 `json:"input_tokens"`
						CachedIn   int64 `json:"cached_input_tokens"`
						CacheWrite int64 `json:"cache_write_input_tokens"`
						Out        int64 `json:"output_tokens"`
					} `json:"total_token_usage"`
					Last struct {
						In int64 `json:"input_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
				RateLimits map[string]struct {
					UsedPercent float64 `json:"used_percent"`
					ResetsAt    int64   `json:"resets_at"`
				} `json:"rate_limits"`
			}
			if json.Unmarshal(raw.Payload, &payload) != nil {
				continue
			}
			if payload.Model != "" {
				model = cleanModel(payload.Model)
			}
			if payload.ServiceTier != "" && payload.ServiceTier != "default" {
				tier = payload.ServiceTier
			}
			if payload.ThreadSettings.ServiceTier != "" && payload.ThreadSettings.ServiceTier != "default" {
				tier = payload.ThreadSettings.ServiceTier
			}
			if payload.ThreadSettings.Model != "" {
				model = cleanModel(payload.ThreadSettings.Model)
			}
			if raw.Type != "event_msg" || payload.Type != "token_count" {
				continue
			}
			when, err := time.Parse(time.RFC3339Nano, raw.Timestamp)
			if err != nil {
				continue
			}
			if when.After(latestAt) || latestAt.IsZero() {
				latestAt = when
				// Codex input_tokens is the whole prompt: cached reads and cache writes are
				// subsets of it, so the uncached part is what is left after both.
				total := tokenTotals{In: payload.Info.Total.In - payload.Info.Total.CachedIn - payload.Info.Total.CacheWrite, CachedIn: payload.Info.Total.CachedIn, CacheWrite: payload.Info.Total.CacheWrite, Out: payload.Info.Total.Out}
				if total.In < 0 {
					total.In = 0
				}
				// Per turn: the delta since the previous token_count, billed at the long
				// context rate when this turn's input crossed the threshold, and at the
				// session's service tier.
				delta := tokenTotals{In: total.In - prevTotal.In, CachedIn: total.CachedIn - prevTotal.CachedIn, CacheWrite: total.CacheWrite - prevTotal.CacheWrite, Out: total.Out - prevTotal.Out}
				if delta.In < 0 || delta.CachedIn < 0 || delta.CacheWrite < 0 || delta.Out < 0 {
					delta = total // the counter reset (new thread); count the whole thing once
				}
				prevTotal = total
				key := model
				if tier != "" {
					key += "@" + tier
				}
				if payload.Info.Last.In > longContextTokens {
					key += "+long"
				}
				turns[key] = turns[key].plus(delta)

				for name, window := range payload.RateLimits {
					reset := ""
					if window.ResetsAt > 0 {
						reset = time.Unix(window.ResetsAt, 0).UTC().Format(time.RFC3339)
					}
					parsed := quotaWindow{Pct: window.UsedPercent, ResetsAt: reset}
					switch name {
					case "primary":
						latestQuota.Primary = parsed
					case "secondary":
						latestQuota.Secondary = parsed
					}
				}
				latestQuota.Present = len(payload.RateLimits) > 0
			}
		}
		if err := scanner.Err(); err != nil {
			return file, err
		}
		cursor.Model, cursor.Tier, cursor.Total = model, tier, prevTotal
		if !latestAt.IsZero() {
			file.Events = nil
			for key, tokens := range turns {
				file.Events = append(file.Events, usageEvent{Model: key, Timestamp: latestAt, Tokens: tokens})
			}
			sort.Slice(file.Events, func(i, j int) bool { return file.Events[i].Model < file.Events[j].Model })
			file.CodexQuota = latestQuota
			file.QuotaAt = latestAt
		}
	}
	return file, nil
}

func cleanModel(model string) string {
	model = strings.TrimSpace(model)
	if slash := strings.LastIndex(model, "/"); slash >= 0 {
		model = model[slash+1:]
	}
	return model
}

// usageFile keeps quota metadata out of the persisted event list through a private field.
// It is rebuilt from Codex files on every changed-file parse.
func (f usageFile) quota() codexQuota { return f.CodexQuota }

func rebuildDays(store *usageStore, cfg pricingConfig, now time.Time) {
	store.Days = map[string]usageDay{}
	sessionSeen := map[string]map[string]bool{}
	// Sorted, so a parent session (s1.jsonl) keeps a message before its forks (s1/subagents/...).
	paths := make([]string, 0, len(store.Files))
	for path := range store.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	prices := map[string]pricing{}
	claudeSeen := map[string]bool{}

	for _, path := range paths {
		file := store.Files[path]
		var currentDay time.Time
		var day, key string
		for event := range file.events {
			if event.Tokens.In == 0 && event.Tokens.CachedIn == 0 && event.Tokens.CacheWrite == 0 && event.Tokens.Out == 0 {
				continue // synthetic or empty messages carry no usage and would only add noise rows
			}
			if file.Provider == "claude" && event.ID != "" {
				if claudeSeen[event.ID] {
					continue
				}
				claudeSeen[event.ID] = true
			}
			if stamp := event.Timestamp.UTC().Truncate(24 * time.Hour); day == "" || stamp != currentDay {
				currentDay = stamp
				day = stamp.Format("2006-01-02")
				key = file.Provider + "|" + day
			}
			row := store.Days[key]
			row.Provider = file.Provider
			row.Day = day
			row.Tokens.add(event.Tokens)
			if row.Models == nil {
				row.Models = map[string]usageModelDay{}
			}
			model := event.Model
			modelRow := row.Models[model]
			modelRow.Tokens.add(event.Tokens)
			p, ok := prices[model]
			if !ok {
				p = pricingFor(model, cfg)
				prices[model] = p
			}
			modelRow.CostUSD += estimateCost(event.Tokens, p)
			modelRow.PriceSet = modelRow.PriceSet || p.Set
			row.Models[model] = modelRow
			row.CostUSD += estimateCost(event.Tokens, p)
			if sessionSeen[key] == nil {
				sessionSeen[key] = map[string]bool{}
			}
			if !sessionSeen[key][path] {
				row.Sessions++
				sessionSeen[key][path] = true
			}
			store.Days[key] = row
		}
	}
	store.refreshCodexQuota(now)
	store.UpdatedAt = now.UTC()
}

func pruneStore(store *usageStore, now time.Time) {
	cutoff := now.UTC().AddDate(0, 0, -30).Format("2006-01-02")
	for key, day := range store.Days {
		if day.Day < cutoff {
			delete(store.Days, key)
		}
	}
	cutoffTime := now.AddDate(0, 0, -30)
	filtered := store.QuotaHistory[:0]
	for _, sample := range store.QuotaHistory {
		if sample.At.After(cutoffTime) {
			filtered = append(filtered, sample)
		}
	}
	store.QuotaHistory = filtered
}

func snapshotFromStore(store usageStore, days int, now time.Time) usageResponse {
	if days < 1 {
		days = 1
	}
	if days > 30 {
		days = 30
	}
	providers := map[string]usageProviderResponse{}
	for _, provider := range []string{"claude", "codex"} {
		response := usageProviderResponse{Days: []usageDayResponse{}}
		localDay := now.In(time.Local).Format("2006-01-02")
		response.LocalDay = localDay
		for _, day := range store.Days {
			if day.Provider != provider {
				continue
			}
			if day.Day == localDay {
				response.Today = usageSummary{Tokens: day.Tokens, CostUSD: day.CostUSD}
			}
			if day.Day >= now.UTC().AddDate(0, 0, -(days-1)).Format("2006-01-02") && day.Day <= now.UTC().Format("2006-01-02") {
				models := map[string]usageModelResponse{}
				for model, item := range day.Models {
					models[model] = usageModelResponse{Tokens: item.Tokens, CostUSD: item.CostUSD, PriceSet: item.PriceSet}
				}
				response.Days = append(response.Days, usageDayResponse{Day: day.Day, Tokens: day.Tokens, CostUSD: day.CostUSD, Models: models})
			}
		}
		sort.Slice(response.Days, func(i, j int) bool { return response.Days[i].Day < response.Days[j].Day })
		response.Sessions = countSessions(store.Files, provider, now.UTC().AddDate(0, 0, -(days-1)), now.UTC())
		if provider == "claude" && store.ClaudeQuota.Present {
			response.Quota = &usageQuota{FiveHour: &store.ClaudeQuota.FiveHour, SevenDay: &store.ClaudeQuota.SevenDay, SampledAt: store.ClaudeQuota.SampledAt.UTC().Format(time.RFC3339), Error: store.ClaudeQuota.Error}
			if store.ClaudeQuota.Opus != nil {
				if response.Quota.Models == nil {
					response.Quota.Models = map[string]*quotaWindow{}
				}
				response.Quota.Models["opus"] = store.ClaudeQuota.Opus
			}
			if store.ClaudeQuota.Sonnet != nil {
				if response.Quota.Models == nil {
					response.Quota.Models = map[string]*quotaWindow{}
				}
				response.Quota.Models["sonnet"] = store.ClaudeQuota.Sonnet
			}
		}
		if provider == "codex" && store.CodexQuota.Present {
			response.Quota = &usageQuota{FiveHour: &store.CodexQuota.Primary, SevenDay: &store.CodexQuota.Secondary}
		}
		providers[provider] = response
	}
	updated := store.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	return usageResponse{Providers: providers, Device: deviceName(), UpdatedAt: updated.UTC().Format(time.RFC3339)}
}

func countSessions(files map[string]usageFile, provider string, since, until time.Time) int {
	count := 0
	for _, file := range files {
		if file.Provider != provider {
			continue
		}
		if !file.last.IsZero() && !file.last.After(until) {
			if !file.last.Before(since) {
				count++
			}
			continue
		}
		for event := range file.events {
			if !event.Timestamp.Before(since) && !event.Timestamp.After(until) {
				count++
				break
			}
		}
	}
	return count
}

// readClaudeCredentials returns the Claude Code login JSON. Linux keeps it in
// ~/.claude/.credentials.json; macOS keeps it in the login Keychain under the
// "Claude Code-credentials" service, which the security tool can read for the same user.
func readClaudeCredentials(ctx context.Context, path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil || !errors.Is(err, os.ErrNotExist) || runtime.GOOS != "darwin" {
		return b, err
	}
	out := strings.TrimSpace(command(ctx, 3*time.Second, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w"))
	if out == "" {
		return nil, os.ErrNotExist
	}
	return []byte(out), nil
}

func refreshClaudeQuota(ctx context.Context, store *usageStore, b []byte, client *http.Client, now time.Time) string {
	var credentials struct {
		Claude struct {
			AccessToken string  `json:"accessToken"`
			ExpiresAt   float64 `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(b, &credentials) != nil || credentials.Claude.AccessToken == "" {
		store.ClaudeQuota.Error = "Claude login is unavailable"
		return "signedOut"
	}
	if credentials.Claude.ExpiresAt > 0 && now.UnixMilli() >= int64(credentials.Claude.ExpiresAt) {
		store.ClaudeQuota.Error = "open Claude Code once to refresh the login"
		return "signedOut"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.anthropic.com/api/oauth/usage", nil)
	if err != nil {
		return "error"
	}
	req.Header.Set("Authorization", "Bearer "+credentials.Claude.AccessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	response, err := client.Do(req)
	if err != nil {
		store.ClaudeQuota.Error = "Claude quota is temporarily unavailable"
		return "error"
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		store.ClaudeQuota.Error = "Claude quota is rate limited, last sample kept"
		return "limited"
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		store.ClaudeQuota.Error = "open Claude Code once to refresh the login"
		return "signedOut"
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		store.ClaudeQuota.Error = "Claude quota is temporarily unavailable"
		return "error"
	}
	var payload claudeQuotaResponse
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload) != nil {
		store.ClaudeQuota.Error = "Claude quota response was invalid"
		return "error"
	}
	store.ClaudeQuota = claudeQuotaState{
		FiveHour:  quotaWindow{Pct: payload.FiveHour.Pct, ResetsAt: payload.FiveHour.ResetsAt},
		SevenDay:  quotaWindow{Pct: payload.SevenDay.Pct, ResetsAt: payload.SevenDay.ResetsAt},
		SampledAt: now.UTC(), Present: true,
	}
	if payload.Opus != nil {
		store.ClaudeQuota.Opus = &quotaWindow{Pct: payload.Opus.Pct, ResetsAt: payload.Opus.ResetsAt}
	}
	if payload.Sonnet != nil {
		store.ClaudeQuota.Sonnet = &quotaWindow{Pct: payload.Sonnet.Pct, ResetsAt: payload.Sonnet.ResetsAt}
	}
	store.QuotaHistory = appendQuotaSample(store.QuotaHistory, "claude", "fiveHour", store.ClaudeQuota.FiveHour, now)
	store.QuotaHistory = appendQuotaSample(store.QuotaHistory, "claude", "sevenDay", store.ClaudeQuota.SevenDay, now)
	return "ok"
}

func appendQuotaSample(history []quotaSample, provider, window string, quota quotaWindow, now time.Time) []quotaSample {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Provider == provider && history[i].Window == window && now.Sub(history[i].At) < 5*time.Minute {
			return history
		}
	}
	return append(history, quotaSample{Provider: provider, Window: window, Pct: quota.Pct, ResetsAt: quota.ResetsAt, At: now.UTC()})
}

// deviceName is what this machine calls itself in usage output: the configured host name when
// boxdeck runs as a server, else the OS hostname (the standalone "boxdeck usage" case).
var configuredDevice string

func deviceName() string {
	if configuredDevice != "" {
		return configuredDevice
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "this device"
}

// lineScanner reads newline separated records like bufio.Scanner but skips a line that is
// longer than max instead of stopping with "token too long". Session logs can hold a single
// multi megabyte line (a pasted image, a huge tool result), and one such line must not hide
// every other event in the file.
type lineScanner struct {
	reader  *bufio.Reader
	max     int
	line    []byte
	err     error
	skipped int
}

func newLineScanner(r io.Reader, max int) *lineScanner {
	return &lineScanner{reader: bufio.NewReaderSize(r, 64<<10), max: max}
}

func (s *lineScanner) Scan() bool {
	for {
		s.line = s.line[:0]
		tooLong := false
		for {
			chunk, err := s.reader.ReadSlice('\n')
			if !tooLong {
				if len(s.line)+len(chunk) > s.max {
					tooLong = true
					s.line = s.line[:0]
				} else {
					s.line = append(s.line, chunk...)
				}
			}
			if err == nil {
				break
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if errors.Is(err, io.EOF) {
				if len(s.line) == 0 && !tooLong {
					return false
				}
				s.err = nil
				if tooLong {
					s.skipped++
					return false
				}
				return true
			}
			s.err = err
			return false
		}
		if tooLong {
			s.skipped++
			continue
		}
		s.line = bytes.TrimRight(s.line, "\r\n")
		return true
	}
}

func (s *lineScanner) Bytes() []byte { return s.line }
func (s *lineScanner) Err() error    { return s.err }
