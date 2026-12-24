package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
)

// The producer publishes immutable directories and replaces film.json last.
// Only named files from the current complete set may pass the display gate.
var filmPath = regexp.MustCompile("^/tv/film/([A-Za-z0-9_-]{1,64})/(home|in|agents|back)\\.mp4$")
var filmVersion = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
var filmDigest = regexp.MustCompile("^[0-9a-f]{64}$")

type filmClip struct {
	Frames int            `json:"frames"`
	Bytes  int64          `json:"bytes"`
	SHA256 string         `json:"sha256"`
	Places [][][3]float64 `json:"places"`
}
type filmSet struct {
	Schema  int                 `json:"schema"`
	Version string              `json:"version"`
	Width   int                 `json:"width"`
	Height  int                 `json:"height"`
	FPS     int                 `json:"fps"`
	Clips   map[string]filmClip `json:"clips"`
}

type filmStore struct {
	mu      sync.Mutex
	dir     string
	info    os.FileInfo
	current *filmSet
}

func (s *filmStore) load() *filmSet {
	if s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.Open("film.json")
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil
	}
	data := s.current
	if data == nil || !os.SameFile(st, s.info) || st.ModTime() != s.info.ModTime() || st.Size() != s.info.Size() {
		raw, err := io.ReadAll(io.LimitReader(f, (4<<20)+1))
		data = new(filmSet)
		if err != nil || int64(len(raw)) != st.Size() || json.Unmarshal(raw, data) != nil || !data.valid() {
			return nil
		}
	}
	for name, clip := range data.Clips {
		info, err := root.Stat(data.Version + "/" + name + ".mp4")
		if err != nil || !info.Mode().IsRegular() || info.Size() != clip.Bytes {
			return nil
		}
	}
	s.info, s.current = st, data
	return data
}

func (s *filmSet) valid() bool {
	if s.Schema != 1 || s.Width != 1920 || s.Height != 1080 || s.FPS != 60 || !filmVersion.MatchString(s.Version) || len(s.Clips) != 4 {
		return false
	}
	var total int64
	var count int
	for _, key := range []string{"home", "in", "agents", "back"} {
		c := s.Clips[key]
		if c.Frames < 1 || c.Bytes < 1 || c.Bytes > 96<<20 || !filmDigest.MatchString(c.SHA256) {
			return false
		}
		if (key == "in" || key == "back") && c.Frames != 114 {
			return false
		}
		total += c.Bytes
		if len(c.Places) != 1 && len(c.Places) != c.Frames {
			return false
		}
		for _, frame := range c.Places {
			if count == 0 {
				count = len(frame)
			}
			if count < 1 || count > 64 || len(frame) != count {
				return false
			}
			for _, p := range frame {
				if p[2] < 0 || p[2] > 1 {
					return false
				}
			}
		}
	}
	return total <= 256<<20
}

func (s *filmStore) serve(w http.ResponseWriter, r *http.Request) {
	current := s.load()
	if current == nil {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/tv/film.json" {
		// Encode the known fields only. No paths, private metadata or raw JSON.
		jsonReply(w, http.StatusOK, current)
		return
	}
	match := filmPath.FindStringSubmatch(r.URL.Path)
	if match == nil || match[1] != current.Version {
		http.NotFound(w, r)
		return
	}
	name := match[2] + ".mp4"
	f, err := os.OpenInRoot(s.dir, current.Version+"/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	clip := current.Clips[strings.TrimSuffix(name, ".mp4")]
	if err != nil || !info.Mode().IsRegular() || info.Size() != clip.Bytes {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("ETag", "\""+clip.SHA256+"\"")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, name, info.ModTime(), f)
}
