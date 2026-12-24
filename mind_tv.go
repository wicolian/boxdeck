package main

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type tvDevice struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Paired int64  `json:"pairedAt"`
}
type tvSettings struct {
	Show    bool       `json:"showTitles"`
	Devices []tvDevice `json:"devices"`
}
type tvChallenge struct {
	code, name string
	display    bool
	expires    time.Time
}
type tvRegistry struct {
	films filmStore
	sync.Mutex
	path                   string
	data                   tvSettings
	pending                map[string]tvChallenge
	reset                  time.Time
	starts, guesses, polls int
}

func newTV(cfg config) *tvRegistry {
	v := &tvRegistry{path: filepath.Join(filepath.Dir(cfg.path), "tv.json"), pending: map[string]tvChallenge{}}
	v.films.dir = os.Getenv("BOXDECK_TV_FILMS")
	var data tvSettings
	if b, e := os.ReadFile(v.path); e == nil && json.Unmarshal(b, &data) == nil {
		v.data = data
	}
	if v.data.Devices == nil {
		v.data.Devices = []tvDevice{}
	}
	return v
}

func (v *tvRegistry) save(next tvSettings) bool {
	b, err := json.Marshal(next)
	if err != nil || atomicEditWrite(v.path, b, 0600) != nil {
		return false
	}
	v.data = next
	return true
}
func (a *app) tvSession(r *http.Request) (ok, hidden bool) {
	v := a.tv
	v.Lock()
	defer v.Unlock()
	if a.readOnlyBearer(r) {
		return true, !v.data.Show
	}
	c, err := r.Cookie("boxdeck_tv")
	if err != nil {
		return false, true
	}
	id := a.sign("tv:" + c.Value)
	for _, d := range v.data.Devices {
		if d.ID == id {
			return true, !v.data.Show
		}
	}
	return false, true
}

func (a *app) tvAPI(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	display := path == "/tv/start" || path == "/tv/poll"
	if display {
		path = "/api" + path
	}
	if path != "/api/tv/start" && path != "/api/tv/poll" && !a.ownerCookie(r) {
		jsonReply(w, 403, object{"error": "Sign in to manage TVs"})
		return
	}
	v := a.tv
	if path == "/api/tv/devices" && r.Method == "GET" {
		v.Lock()
		data := v.data
		v.Unlock()
		jsonReply(w, 200, data)
		return
	}
	if !requireMethod(w, r, "POST") {
		return
	}
	if !sameOrigin(r) || r.Header.Get("Upgrade") != "" {
		http.Error(w, "Forbidden", 403)
		return
	}
	var body struct {
		Code, Name, Ticket, ID string
		DisplayOnly            bool `json:"displayOnly"`
		ShowTitles             *bool
	}
	if r.ContentLength != 0 && json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&body) != nil {
		jsonReply(w, 400, object{"error": "Invalid request"})
		return
	}
	now := time.Now()
	v.Lock()
	defer v.Unlock()
	if !now.Before(v.reset) {
		v.reset = now.Add(time.Minute)
		v.starts, v.guesses, v.polls = 0, 0, 0
	}
	for k, p := range v.pending {
		if !now.Before(p.expires) {
			delete(v.pending, k)
		}
	}
	limited := func(n *int, max int) bool {
		*n++
		if *n <= max {
			return false
		}
		w.Header().Set("Retry-After", "60")
		jsonReply(w, 429, object{"error": "Try again in a minute"})
		return true
	}
	next := v.data
	next.Devices = slices.Clone(next.Devices)
	switch path {
	case "/api/tv/start":
		if limited(&v.starts, 6) {
			return
		}
		code := rand.Text()[:6]
		for _, p := range v.pending {
			if p.code == code {
				jsonReply(w, 409, object{"error": "Try again"})
				return
			}
		}
		ticket := rand.Text()
		expires := now.Add(5 * time.Minute)
		v.pending[ticket] = tvChallenge{code: code, expires: expires, display: display}
		jsonReply(w, 200, object{"code": code, "ticket": ticket, "expiresAt": expires.UnixMilli()})
		return
	case "/api/tv/approve":
		if limited(&v.guesses, 10) {
			return
		}
		for ticket, p := range v.pending {
			if p.code != strings.ToUpper(strings.TrimSpace(body.Code)) || p.name != "" || (body.DisplayOnly && !p.display) {
				continue
			}
			p.name = strings.TrimSpace(body.Name)
			if p.name == "" {
				p.name = "TV"
			}
			v.pending[ticket] = p
			jsonReply(w, 200, object{"ok": true})
			return
		}
		jsonReply(w, 400, object{"error": "Check the code or get a new one"})
		return
	case "/api/tv/poll":
		if limited(&v.polls, 240) {
			return
		}
		p, ok := v.pending[body.Ticket]
		if !ok || p.display != display {
			jsonReply(w, 200, object{"state": "expired"})
			return
		}
		if p.name == "" {
			jsonReply(w, 200, object{"state": "pending"})
			return
		}
		secret := rand.Text()
		name, scope, domain := "boxdeck_tv", "/", "tv:"
		if display {
			name, scope, domain = displayCookie, "/tv", "display:"
		}
		next.Devices = append(next.Devices, tvDevice{a.sign(domain + secret), p.name, now.UnixMilli()})
		if v.save(next) {
			delete(v.pending, body.Ticket)
			http.SetCookie(w, &http.Cookie{Name: name, Value: secret, Path: scope, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 365 * 86400})
			jsonReply(w, 200, object{"state": "paired"})
			return
		}
	case "/api/tv/revoke", "/api/tv/settings":
		if path == "/api/tv/revoke" {
			next.Devices = slices.DeleteFunc(next.Devices, func(d tvDevice) bool { return d.ID == body.ID })
		} else if body.ShowTitles != nil {
			next.Show = *body.ShowTitles
		} else {
			jsonReply(w, 400, object{"error": "Set showTitles"})
			return
		}
		if v.save(next) {
			jsonReply(w, 200, object{"ok": true})
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	jsonReply(w, 500, object{"error": "Could not save TV settings"})
}

// A paired cookie is never an owner credential. Keep it out of the generic
// auth path, including the legacy file server, terminal and MCP dispatcher.
func (a *app) serveTV(w http.ResponseWriter, r *http.Request) bool {
	bearer := a.readOnlyBearer(r)
	if !bearer && strings.HasPrefix(r.URL.Path, "/api/tv/") {
		a.tvAPI(w, r)
		return true
	}
	_, err := r.Cookie("boxdeck_tv")
	// An owner may pair the browser they are signed in with. Owner access wins.
	if !bearer && (err != nil || a.ownerCookie(r)) {
		return false
	}
	tv, hidden := a.tvSession(r)
	if !tv {
		return false
	}
	path := r.URL.Path
	if (r.Method == "GET" || r.Method == "HEAD") && r.Header.Get("Upgrade") == "" {
		switch path {
		case machinePath:
			a.machineReadsAPI(w, r, true)
			return true
		case "/api/mind", "/api/mind/live", "/api/events", "/api/history", "/api/cost", "/api/limits", "/api/ontology":
			a.mindAPI(w, r, hidden)
			return true
		case "/api/stream":
			if bearer || r.Method != "GET" {
				return false
			}
			a.streamTV(w, r)
			return true
		case "/api/health", "/tv":
			return false
		}
		if bearer && readOnlyAllows(r) {
			return false
		}
	}
	jsonReply(w, 403, object{"error": "TV access is read-only"})
	return true
}

func (a *app) streamTV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	session := a.jarvisSession(r)
	announcements, leave := a.jarvis.subscribe(strings.TrimPrefix(session, "tv:"), session)
	defer leave()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		ok, hidden := a.tvSession(r)
		if !ok || !a.sendMind(w, hidden) {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-a.ctx.Done():
			return
		case out := <-announcements:
			if ok, _ := a.tvSession(r); !ok || !sendJarvis(w, out) {
				return
			}
		case <-tick.C:
			a.announceJarvis()
		}
	}
}
