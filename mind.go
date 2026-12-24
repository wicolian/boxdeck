package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type mindPayload struct {
	raw, zipped []byte
	tag         string
}

func (p mindPayload) send(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Vary", "Accept-Encoding, Cookie, Authorization")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", p.tag)
	if r.Header.Get("If-None-Match") == p.tag {
		w.WriteHeader(304)
		return
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(p.zipped)
		return
	}
	w.Write(p.raw)
}

type mindSnapshot struct {
	graphOnce sync.Once
	graph     *mindGraph
	mindIndex
	full, hidden mindPayload
	finished     []object
	source       string
}
type mindService struct {
	db             *sql.DB
	env, machine   string
	demo           bool
	snapshot       atomic.Pointer[mindSnapshot]
	live           atomic.Pointer[object]
	scanMS, liveUS atomic.Int64
}

func newMind(c config) *mindService {
	m := &mindService{machine: c.Host, demo: os.Getenv("BOXDECK_DEMO") == "1"}
	if m.demo {
		m.machine = "Studio"
		m.publish(demoIndex(), "demo")
		m.updateLive(context.Background())
	} else {
		path := c.T3Path
		if path == "" {
			path = filepath.Join(c.home, ".t3", "userdata", "statev2.sqlite")
		}
		m.db, _ = openMind(path)
		m.env = strings.TrimSpace(readFile(filepath.Join(filepath.Dir(path), "environment-id")))
		m.publish(mindIndex{}, "none")
	}
	return m
}

func (m *mindService) run(ctx context.Context) {

	history := time.NewTicker(15 * time.Second)
	defer history.Stop()
	live := time.NewTicker(2 * time.Second)
	defer live.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			m.updateLive(ctx)
			select {
			case <-ctx.Done():
				return
			case <-live.C:
			}
		}
	}()
	for {
		if !m.demo && m.db != nil {
			start := time.Now()
			current := m.snapshot.Load()
			idx, changed, err := readIndex(ctx, m.db, current.mindIndex)
			if err == nil && changed {
				if current.source == "none" {
					m.scanMS.Store(time.Since(start).Milliseconds())
				}
				m.publish(idx, "t3")
			}
		}
		select {
		case <-ctx.Done():
			<-done
			return
		case <-history.C:
		}
	}
}

func (m *mindService) publish(idx mindIndex, source string) {
	s := &mindSnapshot{mindIndex: idx, source: source, finished: []object{}}
	threads := make([]mindThread, 0, len(idx.threads))
	counts := map[string]int{"threads": len(idx.threads), "runs": 0, "steps": 0, "subagents": 0}
	totals := map[string]int{}
	for _, th := range idx.threads {
		threads = append(threads, *th)
		totals[th.Project]++
		counts["runs"] += th.Runs
		counts["steps"] += th.Steps
		counts["subagents"] += len(th.agents)
		for _, run := range th.runs {
			if run.end > 0 {
				s.finished = append(s.finished, object{"threadId": th.ID, "title": th.Title, "projectId": th.Project, "state": run.state, "at": run.end})
			}
		}
	}
	sort.Slice(s.finished, func(i, j int) bool { return s.finished[i]["at"].(int64) > s.finished[j]["at"].(int64) })
	s.finished = append([]object{}, s.finished[:min(len(s.finished), 8)]...)
	sort.Slice(threads, func(i, j int) bool { return threads[i].ID < threads[j].ID })
	projects := []object{}
	for id, n := range totals {
		projects = append(projects, object{"id": id, "name": idx.projects[id], "threads": n})
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i]["id"].(string) < projects[j]["id"].(string) })
	now := time.Now().UnixMilli()
	encode := func(hidden bool) mindPayload {
		raw, _ := json.Marshal(object{"t": now, "source": source, "counts": counts, "projects": projects, "threads": threads, "titlesHidden": hidden})
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
		z.Write(raw)
		z.Close()
		return mindPayload{raw, b.Bytes(), fmt.Sprintf(`W/"%x"`, sha256.Sum256(raw))}
	}
	s.full = encode(false)
	for i := range threads {
		threads[i].Title = ""
	}
	s.hidden = encode(true)
	m.snapshot.Store(s)
}

func (m *mindService) updateLive(ctx context.Context) {
	now := time.Now()
	s := m.snapshot.Load()
	var agents, needs []object
	var err error
	if m.demo {
		agents, needs = demoLive(s, now)
	} else if m.db != nil {
		agents, needs, err = readActive(ctx, m.db, m.machine)
		m.liveUS.Store(time.Since(now).Microseconds())
	}
	if err != nil || agents == nil {
		if last := m.live.Load(); last != nil {
			stale := maps.Clone(*last)
			stale["stale"] = true
			m.live.Store(&stale)
		}
		return
	}
	data := object{"t": now.UnixMilli(), "agents": agents, "needsYou": needs, "finished": s.finished, "titlesHidden": false, "stale": false}
	m.live.Store(&data)
}
func (m *mindService) liveData(hidden bool) object {
	v := m.live.Load()
	if v == nil {
		return object{"t": 0, "stale": true, "agents": []object{}, "needsYou": []object{}, "finished": []object{}, "titlesHidden": hidden}
	}
	if !hidden {
		return *v
	}
	out := maps.Clone(*v)
	out["titlesHidden"] = true
	for _, key := range []string{"agents", "needsYou", "finished"} {
		rows := []object{}
		for _, row := range out[key].([]object) {
			x := maps.Clone(row)
			x["title"] = ""
			rows = append(rows, x)
		}
		out[key] = rows
	}
	return out
}
func (m *mindService) detail(w http.ResponseWriter, r *http.Request) {
	idx := m.snapshot.Load()
	th := idx.threads[r.URL.Query().Get("id")]
	if th == nil {
		jsonReply(w, 404, object{"error": "Thread unavailable"})
		return
	}
	children := []*mindThread{}
	for _, c := range idx.threads {
		if c.Parent == th.ID {
			children = append(children, c)
		}
	}
	link := ""
	if m.env != "" {
		link = "t3-thread://v2/" + url.PathEscape(m.env) + "/" + url.PathEscape(th.ID)
	}
	var steps []object
	if m.demo {
		steps = []object{{"kind": "command", "label": "Running tests", "at": th.Updated}}
	} else {
		var err error
		steps, err = recentSteps(r.Context(), m.db, th.ID)
		if err != nil {
			jsonReply(w, 503, object{"error": "Steps unavailable"})
			return
		}
	}
	jsonReply(w, 200, struct {
		*mindThread
		ParentThread *mindThread   `json:"parent"`
		Children     []*mindThread `json:"children"`
		StepsRecent  []object      `json:"stepsRecent"`
		PRs          []githubPR    `json:"pullRequests"`
		OpenURL      string        `json:"openUrl"`
	}{th, idx.threads[th.Parent], children, steps, th.prs, link})
}

func mindPath(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/mind", "/api/mind/thread", "/api/mind/live", "/api/limits", "/api/cost", "/api/ontology", "/api/ontology/search", "/api/ontology/object", "/api/history":
		return true
	case "/api/events":
		return r.URL.Query().Has("limit") || strings.Contains(r.Header.Get("Accept"), "application/json")
	}
	return false
}

func (a *app) mindAPI(w http.ResponseWriter, r *http.Request, hidden bool) {
	if r.Method != "GET" && r.Method != "HEAD" {
		jsonReply(w, 405, object{"error": "Use GET"})
		return
	}
	m := a.mind
	switch r.URL.Path {
	case "/api/mind":
		s := m.snapshot.Load()
		w.Header().Set("Server-Timing", fmt.Sprintf("scan;dur=%d", m.scanMS.Load()))
		if hidden {
			s.hidden.send(w, r)
		} else {
			s.full.send(w, r)
		}
	case "/api/mind/live":
		w.Header().Set("Server-Timing", fmt.Sprintf("live;dur=%.3f", float64(m.liveUS.Load())/1000))
		jsonReply(w, 200, m.liveData(hidden))
	case "/api/ontology", "/api/ontology/search", "/api/ontology/object":
		v, status := a.ontology(r.URL.Path, r.URL.Query().Get("id"), r.URL.Query().Get("q"))
		jsonReply(w, status, v)
	case "/api/events", "/api/history":
		a.machineAPI(w, r)
	case "/api/cost":
		a.costAPI(w, r)
	case "/api/limits":
		jsonReply(w, 200, object{"t": time.Now().UnixMilli(), "accounts": a.limitAccounts()})
	case "/api/mind/thread":
		m.detail(w, r)
	default:
		http.NotFound(w, r)
	}
}
