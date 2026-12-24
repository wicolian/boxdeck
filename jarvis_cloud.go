package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"hash"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	jarvisLimit   = "Daily voice budget reached. Type a question for a text answer."
	jarvisMissing = "Speech isn't set up. Type your question."
	jarvisOffline = "Speech is offline. Type your question or try again."
	jarvisQuota   = "Speech quota reached. Type your question."
	elevenAPI     = "https://api.elevenlabs.io/v1/"
)

var jarvisVoices = map[string]string{"Daniel": "onwK4e9ZLuTAKqWW03F9", "Aoife": "63T2Z5X6a8FKjTpmpqjH", "George": "JBFqnCBsd6RMkjVDRZzb", "Eldrin": "6WwXjDDEMyNmFG95zycZ"}

// Never forward provider credentials on a redirect or relay an upstream error body.
var jarvisHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (j *jarvisService) eleven(ctx context.Context, path, kind string, body io.Reader) (*http.Response, string) {
	method := "POST"
	if body == nil {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(ctx, method, elevenAPI+path, body)
	if err != nil {
		return nil, jarvisOffline
	}
	req.Header.Set("xi-api-key", j.speechKey)
	req.Header.Set("Content-Type", kind)
	if method == "GET" {
		key := make([]byte, 16)
		rand.Read(key)
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(key))
		req.Header.Set("Sec-WebSocket-Version", "13")
	}
	res, err := jarvisHTTP.Do(req)
	if err != nil {
		return nil, jarvisOffline
	}
	upgraded := method == "GET" && res.StatusCode == http.StatusSwitchingProtocols &&
		res.Header.Get("Sec-WebSocket-Accept") == websocketAccept(req.Header.Get("Sec-WebSocket-Key"))
	if upgraded || method == "POST" && res.StatusCode == http.StatusOK {
		return res, ""
	}
	defer res.Body.Close()
	var problem struct{ Detail struct{ Status string } }
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&problem)
	if problem.Detail.Status == "quota_exceeded" {
		return nil, jarvisQuota
	}
	switch res.StatusCode {
	case 401, 403:
		return nil, jarvisMissing
	case 402, 429:
		return nil, jarvisQuota
	}
	return nil, jarvisOffline
}

const scribePath = "speech-to-text/realtime?model_id=scribe_v2_realtime&audio_format=pcm_16000&language_code=en&commit_strategy=manual"

type jarvisConnection struct {
	mu       sync.Mutex
	response *http.Response
	stream   string
	digest   hash.Hash
	sent     int
	closed   bool
}

func scribeChunk(conn io.Writer, pcm []byte, final bool) error {
	chunk, _ := json.Marshal(object{"message_type": "input_audio_chunk", "audio_base_64": base64.StdEncoding.EncodeToString(pcm), "sample_rate": 16000, "commit": final})
	return writeWebSocketFrame(conn, chunk)
}

// Chunk writes are serialized with the final upload. Keep only a fingerprint
// so a late or missing chunk can never change the command a user confirms.
func (j *jarvisService) feed(ctx context.Context, who jarvisClient, stream string, offset int, pcm []byte) bool {
	j.mu.Lock()
	slot := j.listening[who]
	j.mu.Unlock()
	if slot == nil || stream != slot.stream {
		return false
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.closed || slot.response == nil || slot.sent != offset || offset+len(pcm) > 640000 {
		return false
	}
	w, ok := slot.response.Body.(io.Writer)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { slot.response.Body.Close() })
	defer stop()
	if scribeChunk(w, pcm, false) != nil {
		slot.closed = true
		slot.response.Body.Close()
		return false
	}
	slot.digest.Write(pcm)
	slot.sent += len(pcm)
	return true
}

// Start a fresh, private Scribe session while the microphone is recording.
// Never share a transcript context, even between two turns on the same device.
func (j *jarvisService) listen(ctx context.Context, who jarvisClient) string {
	if j.demo || j.speechKey == "" {
		return ""
	}
	j.mu.Lock()
	if _, busy := j.listening[who]; busy || len(j.listening) >= 4 {
		j.mu.Unlock()
		return ""
	}
	slot := &jarvisConnection{stream: rand.Text(), digest: sha256.New()}
	j.listening[who] = slot
	j.mu.Unlock()
	var res *http.Response
	if j.reserve(30 * .22 / 3600) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		res, _ = j.eleven(ctx, scribePath, "", nil)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.listening[who] != slot {
		if res != nil {
			res.Body.Close()
		}
		return ""
	}
	if res == nil {
		delete(j.listening, who)
		return ""
	}
	slot.response = res
	time.AfterFunc(22*time.Second, func() {
		j.mu.Lock()
		if j.listening[who] == slot {
			delete(j.listening, who)
			res.Body.Close()
		}
		j.mu.Unlock()
	})
	return slot.stream
}

func (j *jarvisService) hear(ctx context.Context, who jarvisClient, stream string, pcm []byte) (string, string) {
	if j.demo {
		return "Who needs me?", ""
	}
	if j.speechKey == "" {
		return "", jarvisMissing
	}
	j.mu.Lock()
	slot := j.listening[who]
	var res *http.Response
	if slot != nil && (stream == "" || stream == slot.stream) {
		delete(j.listening, who)
		res = slot.response
	}
	j.mu.Unlock()
	tail := pcm
	if res != nil {
		slot.mu.Lock()
		slot.closed = true
		if slot.sent > 0 {
			if slot.sent >= len(pcm) || stream == "" {
				res.Body.Close()
				res = nil
			} else if sum := sha256.Sum256(pcm[:slot.sent]); bytes.Equal(sum[:], slot.digest.Sum(nil)) {
				tail = pcm[slot.sent:]
			} else {
				res.Body.Close()
				res = nil
			}
		}
		slot.mu.Unlock()
	}
	// A prepared connection was already budgeted. Direct uploads reserve separately.
	if res == nil && !j.reserve(max(15, float64(len(pcm))/32000+5)*0.22/3600) {
		return "", jarvisLimit
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	text, notice := j.realtime(ctx, res, tail)
	if notice != jarvisMissing {
		return text, notice
	}
	// Some keys have batch Scribe but lack the realtime permission.
	if !j.reserve(max(15, float64(len(pcm))/32000) * .20 / 3600) {
		return "", jarvisLimit
	}
	var data bytes.Buffer
	form := multipart.NewWriter(&data)
	form.WriteField("model_id", "scribe_v2")
	form.WriteField("file_format", "pcm_s16le_16")
	form.WriteField("language_code", "en")
	file, _ := form.CreateFormFile("file", "question.pcm")
	file.Write(pcm)
	form.Close()
	res, notice = j.eleven(ctx, "speech-to-text", form.FormDataContentType(), &data)
	if res == nil {
		return "", notice
	}
	defer res.Body.Close()
	var result struct{ Text string }
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result) != nil {
		return "", jarvisOffline
	}
	return result.Text, ""
}

func (j *jarvisService) realtime(ctx context.Context, res *http.Response, pcm []byte) (string, string) {
	if res == nil {
		var notice string
		res, notice = j.eleven(ctx, scribePath, "", nil)
		if res == nil {
			return "", notice
		}
	}
	defer res.Body.Close()
	conn, ok := res.Body.(io.ReadWriteCloser)
	if !ok {
		return "", jarvisOffline
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	// The upgrade has completed. Queue the short recording immediately,
	// without an extra round trip for the provider's greeting.
	for len(pcm) > 0 {
		n := min(32000, len(pcm))
		if scribeChunk(conn, pcm[:n], n == len(pcm)) != nil {
			return "", jarvisOffline
		}
		pcm = pcm[n:]
	}
	reader := bufio.NewReader(conn)
	for {
		op, data, err := readWebSocketFrame(reader)
		if err != nil || op == 8 {
			return "", jarvisOffline
		}
		if op == 9 {
			writeWebSocketControl(conn, 10, data)
			continue
		}
		var msg struct {
			Type string `json:"message_type"`
			Text string
		}
		if json.Unmarshal(data, &msg) != nil {
			return "", jarvisOffline
		}
		switch msg.Type {
		case "session_started":
			continue
		case "committed_transcript":
			return msg.Text, ""
		case "warning", "partial_transcript":
			continue
		case "auth_error", "insufficient_permissions":
			return "", jarvisMissing
		case "quota_exceeded", "rate_limited", "resource_exhausted":
			return "", jarvisQuota
		default:
			return "", jarvisOffline
		}
	}
}

func (j *jarvisService) prepare(session string, out *jarvisReply) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.prepareLocked(session, out)
}

func (j *jarvisService) prepareLocked(session string, out *jarvisReply) {
	now := time.Now()
	j.prune(now)
	switch {
	case j.demo:
		return
	case j.speechKey == "":
		out.Notice = jarvisMissing
	case len(j.speech) >= 256 || j.invalid:
		out.Notice = jarvisOffline
	case j.cap <= 0 || j.settings.Day == now.Format("2006-01-02") && j.settings.Spent+jarvisPrice(out.Say) > j.cap:
		out.Notice = jarvisLimit
	default:
		out.Audio = true
		clip := jarvisClip{session: session, text: out.Say, voice: jarvisVoices[j.settings.Voice], until: now.Add(time.Minute)}
		clip.reusable = cacheableRead(out.Intent) && out.Confirm == nil && len(out.Choices) == 0
		j.speech[out.ID] = clip
	}
}
func jarvisPrice(text string) float64 { return float64(utf8.RuneCountInString(text)) * .04 / 1000 }

func (j *jarvisService) speak(w http.ResponseWriter, r *http.Request, session, id string) {
	j.mu.Lock()
	j.prune(time.Now())
	c, ok := j.speech[id]
	if ok && c.session == session {
		delete(j.speech, id)
	} else {
		ok = false
	}
	key := sha256.Sum256([]byte(session + "\x00" + c.voice + "\x00" + c.text))
	audio := j.audio[key]
	j.mu.Unlock()
	if !ok {
		jsonReply(w, 404, object{"error": "Ask again to hear this answer."})
		return
	}
	if c.reusable && len(audio.mp3) > 0 {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Jarvis-Reused", "audio")
		w.Write(audio.mp3)
		return
	}
	if !j.reserve(jarvisPrice(c.text)) {
		jsonReply(w, 429, object{"error": jarvisLimit})
		return
	}
	data, _ := json.Marshal(object{"text": c.text, "model_id": "eleven_flash_v2_5"})
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, notice := j.eleven(ctx, "text-to-speech/"+c.voice+"/stream?output_format=mp3_44100_128", "application/json", bytes.NewReader(data))
	if res == nil {
		jsonReply(w, 503, object{"error": notice})
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	var cache []byte
	buf := make([]byte, 8192)
	control := http.NewResponseController(w)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if c.reusable && len(cache) <= 256<<10 {
				cache = append(cache, buf[:n]...)
			}
			if _, e := w.Write(buf[:n]); e != nil || control.Flush() != nil {
				return
			}
		}
		if err != nil {
			if err == io.EOF && len(cache) > 0 && len(cache) <= 256<<10 {
				j.mu.Lock()
				if len(j.audio) < 24 {
					j.audio[key] = jarvisAudio{cache, time.Now().Add(2 * time.Minute)}
				}
				j.mu.Unlock()
			}
			return
		}
	}
}

type jarvisChoice struct {
	Type, Choice  string
	Probabilities map[string]float64
}

func (j *jarvisService) choose(ctx context.Context, state, instructions string, choices map[string]string) (string, float64, string) {
	answers, notice := j.jev(ctx, state, object{"pick": object{"type": "choice", "criteria": choices, "instructions": instructions}}, .0002)
	if notice != "" {
		return "", 0, notice
	}
	c := answers["pick"]
	p := c.Probabilities[c.Choice]
	if c.Type != "choice" || strings.TrimSpace(choices[c.Choice]) == "" || p < 0 || p > 1 {
		return "", 0, "Jev returned an invalid decision. Basic questions still work."
	}
	return c.Choice, p, ""
}

func (j *jarvisService) jev(ctx context.Context, state string, questions object, cost float64) (map[string]jarvisChoice, string) {
	if j.decisionKey == "" {
		return nil, "Jev isn't set up. Basic questions still work."
	}
	if !j.reserve(cost) {
		return nil, jarvisLimit
	}
	data, _ := json.Marshal(object{"model": "jev-latest", "state": state, "questions": questions})
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.typesafe.ai/v1/systemone", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+j.decisionKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := jarvisHTTP.Do(req)
	const offline = "Jev is offline. Basic questions still work."
	if err != nil {
		return nil, offline
	}
	defer res.Body.Close()
	if res.StatusCode == 402 || res.StatusCode == 429 {
		return nil, "Jev quota reached. Basic questions still work."
	}
	var result struct{ Answers map[string]jarvisChoice }
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&result) != nil {
		return nil, offline
	}
	return result.Answers, ""
}
