package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type jarvisDevice struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Speak bool   `json:"speak"`
}
type jarvisSettings struct {
	Devices    []jarvisDevice `json:"devices"`
	All        bool           `json:"all"`
	Voice      string         `json:"voice"`
	QuietStart int            `json:"quietStart"`
	QuietEnd   int            `json:"quietEnd"`
	Day        string         `json:"day"`
	Spent      float64        `json:"estimatedUsd"`
}
type jarvisListener struct{ device, session string }

func (a *app) jarvisDevices(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID, Name, Voice      string
		Speak, All           *bool
		QuietStart, QuietEnd *int
	}
	if r.Method == "POST" {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil || in.ID != "" && (!jarvisDeviceID.MatchString(in.ID) || len(in.Name) > 80 || in.Speak == nil) || in.Voice != "" && jarvisVoices[in.Voice] == "" {
			jsonReply(w, 400, object{"error": "Choose a device and a stock voice."})
			return
		}
	} else if r.Method != "GET" {
		jsonReply(w, 405, object{"error": "Use GET or POST."})
		return
	}
	j := a.jarvis
	j.mu.Lock()
	next := j.settings
	if r.Method == "POST" {
		if in.ID != "" {
			next.Devices = slices.DeleteFunc(slices.Clone(next.Devices), func(d jarvisDevice) bool { return d.ID == in.ID })
			if len(next.Devices) >= 64 {
				j.mu.Unlock()
				jsonReply(w, 409, object{"error": "Device list is full."})
				return
			}
			if strings.TrimSpace(in.Name) == "" {
				in.Name = "This device"
			}
			next.Devices = append(next.Devices, jarvisDevice{in.ID, in.Name, *in.Speak})
		}
		if in.All != nil {
			next.All = *in.All
		}
		if in.Voice != "" {
			next.Voice = in.Voice
		}
		if in.QuietStart != nil {
			next.QuietStart = *in.QuietStart
		}
		if in.QuietEnd != nil {
			next.QuietEnd = *in.QuietEnd
		}
		if next.QuietStart < 0 || next.QuietStart > 23 || next.QuietEnd < 0 || next.QuietEnd > 23 {
			j.mu.Unlock()
			jsonReply(w, 400, object{"error": "Use local hours from 0 to 23."})
			return
		}
		if !j.save(next) {
			j.mu.Unlock()
			jsonReply(w, 500, object{"error": "Couldn't save speaker settings."})
			return
		}
	}
	j.mu.Unlock()
	// Publish only the configured secure origin, never user info, a path
	// or a query that might contain a credential.
	var secure string
	if u, err := url.Parse(a.cfg.Jarvis.HTTPSURL); err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" {
		secure = "https://" + u.Host
	}
	jsonReply(w, 200, struct {
		jarvisSettings
		HTTPSURL string `json:"httpsUrl,omitempty"`
		Demo     bool   `json:"demo"`
	}{next, secure, j.demo})
}

func (j *jarvisService) watch(id string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.prune(time.Now())
	if len(j.watched) < 1024 {
		j.watched[id] = time.Now().Add(24 * time.Hour)
	}
}
func (j *jarvisService) subscribe(device, session string) (<-chan jarvisReply, func()) {
	if !jarvisDeviceID.MatchString(device) || session == "" {
		return nil, func() {}
	}
	ch := make(chan jarvisReply, 2)
	j.mu.Lock()
	j.listeners[ch] = jarvisListener{device, session}
	j.mu.Unlock()
	return ch, func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		delete(j.listeners, ch)
		if len(j.listeners) == 0 {
			j.previous = nil
		}
	}
}

func (s jarvisSettings) quiet(hour int) bool {
	if s.QuietStart > s.QuietEnd {
		return hour >= s.QuietStart || hour < s.QuietEnd
	}
	return hour >= s.QuietStart && hour < s.QuietEnd
}

// Snapshot transitions once across all streams. Even a TV paired to an owner
// receives only a project and a fixed job label. Never enqueue a thread title.
func (a *app) announceJarvis() {
	j := a.jarvis
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.listeners) == 0 {
		return
	}
	live := a.mind.liveData(true)
	if live["stale"] == true {
		return
	}
	s := a.mind.snapshot.Load()
	now := time.Now()
	j.prune(now)
	next := map[string]bool{}
	for _, key := range []string{"needsYou", "finished"} {
		for _, row := range live[key].([]object) {
			id := row["threadId"].(string)
			event := fmt.Sprint(key, id, row["at"], row["since"])
			next[event] = true
			if j.previous == nil || j.previous[event] {
				continue
			}
			say := jarvisProject(s, row) + " needs you."
			if key == "finished" {
				if _, ok := j.watched[id]; !ok {
					continue
				}
				delete(j.watched, id)
				say = jarvisProject(s, row) + " finished a run."
			}
			if !j.settings.quiet(now.Hour()) {
				j.broadcast(key, say)
			}
		}
	}
	j.previous = next
}

func (j *jarvisService) broadcast(intent, say string) {
	// Most recently enabled connected device wins. One tab per device.
	for _, d := range slices.Backward(j.settings.Devices) {
		if !d.Speak {
			continue
		}
		for ch, l := range j.listeners {
			if l.device != d.ID || len(ch) == cap(ch) {
				continue
			}
			out := jarvisReply{ID: rand.Text(), Intent: intent, Say: say, Confidence: 1, Timings: map[string]int64{}}
			j.prepareLocked(l.session, &out)
			ch <- out
			if !j.settings.All {
				return
			}
			break
		}
	}
}
func sendJarvis(w http.ResponseWriter, out jarvisReply) bool {
	control := http.NewResponseController(w)
	control.SetWriteDeadline(time.Now().Add(5 * time.Second))
	b, _ := json.Marshal(out)
	_, err := fmt.Fprintf(w, "event: jarvis\ndata: %s\n\n", b)
	return err == nil && control.Flush() == nil
}
