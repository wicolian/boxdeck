package main

import (
	"embed"
	"net/http"
	"sort"
	"strings"
	"time"
)

//go:embed tv.html tv.js tv.css
var displayFiles embed.FS

const displayCookie = "boxdeck_display"

func hasDisplayCookie(r *http.Request) bool {
	_, err := r.Cookie(displayCookie)
	return err == nil
}

func (a *app) pairedDisplay(r *http.Request) bool {
	c, err := r.Cookie(displayCookie)
	if err != nil || c.Value == "" {
		return false
	}
	id := a.sign("display:" + c.Value)
	a.tv.Lock()
	defer a.tv.Unlock()
	for _, d := range a.tv.data.Devices {
		if d.ID == id {
			return true
		}
	}
	return false
}

// A display has its own path-scoped cookie and signing domain. Check it
// before all other authentication, including a simultaneous owner login.
func (a *app) serveDisplay(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	display := hasDisplayCookie(r)
	if !display && path != "/tv" && !strings.HasPrefix(path, "/tv/") {
		return false
	}
	deny := func() bool { jsonReply(w, 403, object{"error": "Display access only"}); return true }
	if r.Header.Get("Upgrade") != "" || a.readOnlyBearer(r) {
		return deny()
	}
	if !display && (path == "/tv/start" || path == "/tv/poll") {
		a.tvAPI(w, r)
		return true
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		return deny()
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	var file, typ string
	fs := displayFiles
	switch path {
	case "/tv", "/tv/":
		file, typ = "tv.html", "text/html; charset=utf-8"
	case "/tv/tv.js":
		file, typ = "tv.js", "text/javascript"
	case "/tv/tv.css":
		file, typ = "tv.css", "text/css"
	case "/tv/vendor/geist.woff2":
		fs, file, typ = mindFiles, "mind/vendor/geist.woff2", "font/woff2"
	case "/tv/mind-readout.css":
		fs, file, typ = mindFiles, "mind/mind-readout.css", "text/css"
	case "/tv/vendor/brain-low.bin":
		fs, file, typ = mindFiles, "mind/vendor/brain-low.bin", "application/octet-stream"
	case "/tv/vendor/signin.webp", "/tv/vendor/brain.webp":
		fs, file, typ = mindFiles, "mind/"+strings.TrimPrefix(path, "/tv/"), "image/webp"
	case "/tv/mind-readout.js", "/tv/mind-scene.js", "/tv/mind-shapes.js", "/tv/mind-fibres.js", "/tv/mind-light.js", "/tv/mind-cortex.js", "/tv/mind-machines.js", "/tv/mind-machine-data.js", "/tv/vendor/three.js":
		fs, file, typ = mindFiles, "mind/"+strings.TrimPrefix(path, "/tv/"), "text/javascript"
	default:
		film := path == "/tv/film.json" || filmPath.MatchString(path)
		if !film && path != "/tv/map" && path != "/tv/state" {
			return deny()
		}
		if !a.pairedDisplay(r) {
			if display {
				http.SetCookie(w, &http.Cookie{Name: displayCookie, Path: "/tv", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
			}
			jsonReply(w, 401, object{"error": "Pair this screen"})
			return true
		}
		if film {
			a.tv.films.serve(w, r)
		} else if path == "/tv/map" {
			a.displayMap(w, r)
		} else {
			jsonReply(w, 200, a.displayState())
		}
		return true
	}
	payload, err := fs.ReadFile(file)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Content-Type", typ)
	if r.Method == "GET" {
		_, _ = w.Write(payload)
	}
	return true
}

func displayProvider(account string) string {
	switch {
	case strings.HasPrefix(strings.ToLower(account), "claude"):
		return "Claude"
	case strings.HasPrefix(strings.ToLower(account), "codex"):
		return "Codex"
	default:
		return "Agent"
	}
}
func (a *app) displayID(kind, id string) string {
	if id == "" {
		return ""
	}
	return a.sign("screen-" + kind + ":" + id)[:20]
}

// Construct an independent representation. No shared thread, step, event,
// machine or project object ever goes directly to a display.
func (a *app) displayMap(w http.ResponseWriter, r *http.Request) {
	s := a.mind.snapshot.Load()
	tag := a.sign("display-map:" + s.full.tag)[:24]
	etag := "\"" + tag + "\""
	w.Header().Set("ETag", etag)
	w.Header().Set("Vary", "Cookie")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(304)
		return
	}
	rows := make([]object, 0, len(s.threads))
	for _, th := range s.threads {
		rows = append(rows, object{"id": a.displayID("thread", th.ID), "projectId": a.displayID("project", th.Project),
			"account": displayProvider(th.Account), "runs": th.Runs, "steps": th.Steps, "createdAt": th.Created, "updatedAt": th.Updated})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i]["id"].(string) < rows[j]["id"].(string) })
	jsonReply(w, 200, object{"threads": rows, "revision": tag})
}

func (a *app) displayState() object {
	live := a.mind.liveData(true)
	active, needs, finished := []object{}, []object{}, []object{}
	for _, kind := range []string{"agents", "needsYou", "finished"} {
		rows, _ := live[kind].([]object)
		for _, row := range rows {
			id, _ := row["threadId"].(string)
			if id == "" {
				continue
			}
			safe := object{"threadId": a.displayID("thread", id)}
			switch kind {
			case "agents":
				parent, _ := row["parentId"].(string)
				account, _ := row["account"].(string)
				started, _ := row["startedAt"].(int64)
				safe["parentId"] = a.displayID("thread", parent)
				safe["account"] = displayProvider(account)
				safe["startedAt"] = started
				active = append(active, safe)
			case "needsYou":
				needs = append(needs, safe)
			case "finished":
				at, _ := row["at"].(int64)
				safe["at"] = at
				finished = append(finished, safe)
			}
		}
	}
	now := time.Now().UnixMilli()
	t, _ := live["t"].(int64)
	stale, _ := live["stale"].(bool)
	version, count := "", 32
	if set := a.tv.films.load(); set != nil {
		version, count = set.Version, len(set.Clips["agents"].Places[0])
	}
	// Waiting lights win the most visible places. They share their agent's
	// place, including on a display with fewer places than live threads.
	present := make(map[string]bool, len(active))
	for _, row := range active {
		present[row["threadId"].(string)] = true
	}
	slots := make(map[string]int, len(active))
	pending := needs[:0]
	if !stale {
		for _, row := range needs {
			id := row["threadId"].(string)
			if _, seen := slots[id]; !present[id] || seen {
				continue
			}
			slots[id] = len(slots) % count
			row["place"] = slots[id]
			pending = append(pending, row)
		}
	}
	for _, row := range active {
		id := row["threadId"].(string)
		if _, seen := slots[id]; !seen {
			slots[id] = len(slots) % count
		}
		row["place"] = slots[id]
	}
	return object{"t": now, "filmVersion": version, "live": object{"t": t, "stale": stale, "agents": active, "needsYou": pending, "finished": finished},
		"limits": displayLimits(a.limitAccounts(), now), "machines": a.displayMachines()}
}

// Use the same main-account preference and stale-reading grace as Mind.
// Only a provider, percentage, public window name and reset time leave here.
func displayLimits(accounts []object, now int64) []object {
	limits := []object{}
	for _, provider := range []string{"Claude", "Codex"} {
		account, chosen := providerLimit(accounts, provider, now)
		if account == nil {
			continue
		}
		entry := object{"provider": provider, "left": nil, "resetAt": nil}
		if chosen != nil {
			entry["left"] = max(0., min(100., 100-chosen.Used))
			entry["window"] = chosen.ID
			if chosen.Reset > 0 {
				entry["resetAt"] = chosen.Reset
			}
		}
		limits = append(limits, entry)
	}
	return limits
}

func (a *app) displayMachines() []object {
	if a.mind.demo {
		return []object{
			{"name": "Studio", "online": true, "cpu": 83, "memory": 79, "disk": 67, "processCount": 300},
			{"name": "Workshop", "online": true, "cpu": 9, "memory": 38, "disk": 94, "processCount": 300},
			{"name": "Pocket", "online": false, "cpu": nil, "memory": nil, "disk": nil, "processCount": nil},
		}
	}
	// Reuse existing machine samples. No subprocesses, peer calls or user
	// files are requested by a remote screen poll.
	var processCount any
	a.live.sampleMu.Lock()
	if a.live.latest.Available && time.Since(a.live.sampler.at) < 2*time.Minute {
		processCount = len(a.live.sampler.all)
	}
	a.live.sampleMu.Unlock()
	history := &a.machines
	history.Lock()
	defer history.Unlock()
	rows := []object{}
	for name, item := range history.last {
		on, _ := item["online"].(bool)
		at, _ := item["at"].(int64)
		fresh := time.Since(time.UnixMilli(at)) < 2*time.Minute
		data := object{"name": name, "online": nil, "cpu": nil, "memory": nil, "disk": nil, "processCount": nil}
		if fresh {
			data["online"] = on
		}
		if on && fresh {
			if name == a.cfg.Host {
				data["processCount"] = processCount
			}
			for dest, field := range map[string]string{"cpu": "cpuPct", "memory": "memPct", "disk": "diskPct"} {
				if value, ok := item[field].(float64); ok {
					data[dest] = value
				}
			}
		}
		rows = append(rows, data)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i]["name"].(string) < rows[j]["name"].(string) })
	return rows
}
