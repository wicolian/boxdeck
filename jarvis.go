package main

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed mind/jarvis.js
var jarvisModule []byte

type jarvisShortcut struct {
	Token string `json:"token"`
	Act   bool   `json:"act"`
}
type jarvisConfig struct {
	HTTPSURL   string           `json:"httpsUrl,omitempty"`
	Shortcuts  []jarvisShortcut `json:"shortcuts,omitempty"`
	ElevenLabs string           `json:"elevenLabsEnv,omitempty"`
	TypeSafe   string           `json:"typeSafeEnv,omitempty"`
	DailyUSD   *float64         `json:"dailyUsd,omitempty"`
	Tokens     []string         `json:"tokens,omitempty"`
	Provider   string           `json:"provider,omitempty"`
	Model      string           `json:"model,omitempty"`
	MCP        string           `json:"t3McpUrl,omitempty"`
	MCPEnv     string           `json:"t3McpEnv,omitempty"`
}

type jarvisService struct {
	prime                            sync.Once
	common                           map[string]jarvisDecision
	audio                            map[[32]byte]jarvisAudio
	decisions                        map[[32]byte]jarvisDecision
	mu                               sync.Mutex
	demo                             bool
	speechKey, decisionKey, mcpToken string
	path                             string
	cap                              float64
	settings                         jarvisSettings
	invalid                          bool
	listening                        map[jarvisClient]*jarvisConnection
	picks                            map[jarvisClient]jarvisPick
	pending                          map[string]jarvisAction
	speech                           map[string]jarvisClip
	listeners                        map[chan jarvisReply]jarvisListener
	watched                          map[string]time.Time
	previous                         map[string]bool
}

func jarvisKey(home, path, name string) string {
	data, err := os.ReadFile(expandHome(path, home))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		if ok && strings.TrimSpace(k) == name {
			return strings.Trim(strings.TrimSpace(v), "\"'")
		}
	}
	return ""
}

func newJarvis(c config, demo bool) *jarvisService {
	j := &jarvisService{audio: map[[32]byte]jarvisAudio{}, decisions: map[[32]byte]jarvisDecision{},
		demo: demo, cap: 1,
		path:      filepath.Join(filepath.Dir(c.path), "jarvis.json"),
		listening: map[jarvisClient]*jarvisConnection{},
		picks:     map[jarvisClient]jarvisPick{},
		pending:   map[string]jarvisAction{},
		speech:    map[string]jarvisClip{},
		watched:   map[string]time.Time{},
		listeners: map[chan jarvisReply]jarvisListener{},
		settings:  jarvisSettings{Voice: "George", QuietEnd: 8, Devices: []jarvisDevice{}},
	}
	if demo {
		j.path = ""
		return j
	}
	if c.Jarvis.DailyUSD != nil {
		j.cap = *c.Jarvis.DailyUSD
	}
	j.speechKey = jarvisKey(c.home, cmp.Or(c.Jarvis.ElevenLabs, "~/.config/elevenlabs.env"), "ELEVENLABS_API_KEY")
	j.decisionKey = jarvisKey(c.home, cmp.Or(c.Jarvis.TypeSafe, "~/.config/typesafe.env"), "TYPESAFE_API_KEY")
	if c.Jarvis.MCPEnv != "" {
		j.mcpToken = jarvisKey(c.home, c.Jarvis.MCPEnv, "T3_MCP_TOKEN")
	}
	if data, err := os.ReadFile(j.path); err == nil {
		j.invalid = json.Unmarshal(data, &j.settings) != nil || jarvisVoices[j.settings.Voice] == ""
	} else if !os.IsNotExist(err) {
		j.invalid = true
	}
	return j
}

func (j *jarvisService) save(next jarvisSettings) bool {
	if j.invalid {
		return false
	}
	if !j.demo {
		b, err := json.Marshal(next)
		if err != nil || atomicEditWrite(j.path, b, 0600) != nil {
			return false
		}
	}
	j.settings = next
	return true
}

// Reserve before contacting a provider, including concurrent requests and failures.
// The ledger stores only the local day and estimated spend, never words or audio.
func (j *jarvisService) reserve(usd float64) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := j.settings
	if day := time.Now().Format("2006-01-02"); s.Day != day {
		s.Day = day
		s.Spent = 0
	}
	s.Spent += usd
	return s.Spent <= j.cap && j.save(s)
}

type jarvisReply struct {
	Choices    []string `json:"choices,omitempty"`
	allowFree  bool
	taskSafe   bool
	ID         string            `json:"id"`
	Heard      string            `json:"heard"`
	Intent     string            `json:"intent"`
	Confidence float64           `json:"confidence"`
	Say        string            `json:"say"`
	Shape      string            `json:"shape,omitempty"`
	Open       map[string]string `json:"open,omitempty"`
	Confirm    *jarvisConfirm    `json:"confirm,omitempty"`
	Timings    map[string]int64  `json:"timings"`
	Audio      bool              `json:"audio"`
	Notice     string            `json:"notice,omitempty"`
}
type jarvisConfirm struct {
	Project string `json:"project,omitempty"`
	Message string `json:"message,omitempty"`
	ID      string `json:"id"`
	Summary string `json:"summary"`
	Expires int64  `json:"expiresAt"`
}
type jarvisClip struct {
	reusable             bool
	session, text, voice string
	until                time.Time
}
type jarvisClient struct{ session, device string }
type jarvisRequest struct {
	Text, Device, Reply, ID string
	Yes                     *bool
}

var jarvisDeviceID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

func (a *app) jarvisSession(r *http.Request) string {
	if hasDisplayCookie(r) {
		return ""
	}
	if id := webSessionID(r); id != "" {
		return a.sign("voice:t3:" + id)
	}
	if c, err := r.Cookie("boxdeck_tv"); err == nil {
		if tv, _ := a.tvSession(r); tv && !a.ownerCookie(r) {
			return "tv:" + a.sign("tv:"+c.Value)
		}
	}
	if token, ok := bearerToken(r); ok && (strings.HasPrefix(token, "bdj_") || tokenMatches(a.cfg.Tokens, token)) {
		return a.sign("voice:" + token)
	}
	if auth := r.Header.Get("Authorization"); auth != "" && !a.ownerCookie(r) {
		return a.sign("voice:" + auth)
	}
	if c, err := r.Cookie("boxdeck"); err == nil {
		return a.sign("voice:" + c.Value)
	}
	return ""
}

func (a *app) serveJarvis(w http.ResponseWriter, r *http.Request) bool {
	if hasDisplayCookie(r) {
		jsonReply(w, 403, object{"error": "Display access only"})
		return true
	}
	token, _ := bearerToken(r)
	shortcut := strings.HasPrefix(token, "bdj_")
	path, route := strings.CutPrefix(r.URL.Path, "/api/jarvis/")
	if !shortcut && r.URL.Path == "/assets/mind/jarvis.js" && !a.readOnlyBearer(r) {
		if tv, _ := a.tvSession(r); !tv && !a.authed(r) {
			a.unauthorized(w, r)
			return true
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Use GET", 405)
			return true
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method == "GET" {
			w.Write(jarvisModule)
		}
		return true
	}
	if !route && !shortcut {
		return false
	}
	reject := func(code int, msg string) bool { jsonReply(w, code, object{"error": msg}); return true }
	if !route || !sameOrigin(r) || r.Header.Get("Upgrade") != "" {
		return reject(403, "Voice access refused.")
	}
	if len(r.Header.Values("Authorization")) > 1 || !shortcut && a.unknownDeckCredential(r) {
		return reject(401, "Sign in again.")
	}
	if a.readOnlyBearer(r) || strings.HasPrefix(token, readOnlyTokenPrefix) {
		return reject(403, "Voice access refused.")
	}
	tv, _ := a.tvSession(r)
	tv = tv && !a.ownerCookie(r)
	say := strings.HasPrefix(path, "say/") && r.Method == "GET"
	if tv && !say {
		return reject(403, "TVs can only play announcements.")
	}
	allowFree := !shortcut
	if shortcut {
		valid := tokenMatches(a.cfg.Jarvis.Tokens, token)
		for _, grant := range a.cfg.Jarvis.Shortcuts {
			if tokenMatches([]string{grant.Token}, token) {
				valid = true
				allowFree = grant.Act
			}
		}
		if !valid || (!say && path != "ask" && path != "confirm") {
			return reject(403, "Check the Shortcut token.")
		}
	} else if !tv && !a.authed(r) {
		a.unauthorized(w, r)
		return true
	}
	session := a.jarvisSession(r)
	if session == "" {
		return reject(403, "Sign in again.")
	}
	if say {
		a.jarvis.speak(w, r, session, strings.TrimPrefix(path, "say/"))
		return true
	}
	if path == "devices" {
		a.jarvisDevices(w, r)
		return true
	}
	if path != "ask" && path != "confirm" && path != "listen" {
		return reject(404, "Unknown voice request.")
	}
	if r.Method != "POST" {
		return reject(405, "Use POST.")
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	device := r.Header.Get("X-Jarvis-Device")
	if path == "listen" {
		if !jarvisDeviceID.MatchString(device) {
			return reject(400, "Choose a device.")
		}
		who := jarvisClient{session, device}
		if stream := r.Header.Get("X-Jarvis-Stream"); stream != "" {
			offset, e := strconv.Atoi(r.Header.Get("X-Jarvis-Offset"))
			pcm, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32000))
			if e != nil || err != nil || len(pcm) < 3200 || len(pcm)%2 != 0 || !a.jarvis.feed(ctx, who, stream, offset, pcm) {
				return reject(409, "Use the final upload.")
			}
			jsonReply(w, 200, object{"accepted": true})
			return true
		}
		if !a.jarvis.demo && a.jarvis.speechKey != "" {
			a.jarvis.prime.Do(func() { go a.jarvis.prepareReads(a.ctx) })
		}
		stream := a.jarvis.listen(ctx, who)
		jsonReply(w, 200, object{"ready": stream != "", "stream": stream})
		return true
	}
	in := jarvisRequest{}
	out := jarvisReply{allowFree: allowFree, ID: rand.Text(), Intent: "unknown", Timings: map[string]int64{}}
	format := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
	if format == "application/json" {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil || json.Unmarshal(b, &in) != nil {
			return reject(400, "Check the request.")
		}
	} else if path == "ask" && format == "audio/pcm" {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32000*20))
		if err != nil || len(b) < 3200 || len(b)%2 != 0 {
			return reject(400, "Record between 0.1 and 20 seconds of mono PCM audio.")
		}
		in.Text, out.Notice = a.jarvis.hear(ctx, jarvisClient{session, device}, r.Header.Get("X-Jarvis-Stream"), b)
		out.Timings["speechMs"] = time.Since(start).Milliseconds()
		if in.Text == "" {
			out.Say = cmp.Or(out.Notice, "I couldn't hear the question. Type it or try again.")
			out.Timings["totalMs"] = time.Since(start).Milliseconds()
			jsonReply(w, 200, out)
			return true
		}
	} else {
		return reject(415, "Send JSON or 16 kHz mono audio/pcm.")
	}
	if h := device; h != "" {
		if in.Device != "" && in.Device != h {
			return reject(400, "Use one device ID.")
		}
		in.Device = h
	}
	if in.Device != "" && !jarvisDeviceID.MatchString(in.Device) || len(in.Text) > 2048 || in.Reply != "" && in.Reply != "text" && in.Reply != "audio" {
		return reject(400, "Check the device, reply format and length.")
	}
	who := jarvisClient{session, in.Device}
	if path == "confirm" {
		if in.Yes == nil || in.ID == "" || in.Device == "" {
			return reject(400, "Send the confirmation, device and your answer.")
		}
		action, ok := a.jarvis.consume(who, in.ID)
		if !ok {
			return reject(409, "Confirmation unavailable. Ask again on this device.")
		}
		out.Intent = action.intent
		out.Confidence = 1
		out.Say = "Cancelled."
		if *in.Yes {
			out.Say = a.performJarvis(ctx, action, &out)
		}
	} else {
		out.Heard = strings.TrimSpace(in.Text)
		if out.Heard == "" {
			return reject(400, "Type a question.")
		}
		a.answerJarvis(ctx, who, &out)
	}
	if in.Reply != "text" && out.Notice != jarvisLimit {
		a.jarvis.prepare(session, &out)
	}
	out.Timings["totalMs"] = time.Since(start).Milliseconds()
	jsonReply(w, 200, out)
	return true
}

func (j *jarvisService) prune(now time.Time) {
	for key, v := range j.audio {
		if !now.Before(v.until) {
			delete(j.audio, key)
		}
	}
	for key, v := range j.decisions {
		if !now.Before(v.until) {
			delete(j.decisions, key)
		}
	}
	for client, p := range j.picks {
		if !now.Before(p.until) {
			delete(j.picks, client)
		}
	}
	for id, p := range j.pending {
		if !now.Before(p.until) {
			delete(j.pending, id)
		}
	}
	for id, c := range j.speech {
		if !now.Before(c.until) {
			delete(j.speech, id)
		}
	}
	for id, t := range j.watched {
		if !now.Before(t) {
			delete(j.watched, id)
		}
	}
}

func (j *jarvisService) consume(who jarvisClient, id string) (jarvisAction, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.prune(time.Now())
	p, ok := j.pending[id]
	if !ok || p.who != who {
		return jarvisAction{}, false
	}
	delete(j.pending, id)
	return p, true
}
