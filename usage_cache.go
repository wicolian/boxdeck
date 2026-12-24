package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Keep the version 2 wire format. A single MarshalIndent of a large store
// keeps several copies of the entire ledger alive during each atomic save.
func writeUsageJSON(w io.Writer, store usageStore) error {
	files := store.Files
	store.Files = nil
	b, err := json.Marshal(store)
	if err != nil {
		return err
	}
	dst := bufio.NewWriter(w)
	dst.Write(b[:len(b)-1])
	dst.WriteString(`,"files":{`)
	enc := json.NewEncoder(dst)
	first := true
	for path, file := range files {
		if !first {
			dst.WriteByte(',')
		}
		first = false
		if err := enc.Encode(path); err != nil {
			return err
		}
		dst.WriteByte(':')
		if file.packed != "" {
			for event := range file.events {
				file.Events = append(file.Events, event)
			}
		}
		if err := enc.Encode(file); err != nil {
			return err
		}
	}
	dst.WriteString("}}")
	return dst.Flush()
}

func readUsageJSON(r io.Reader) (usageStore, error) {
	d := json.NewDecoder(r)
	var s usageStore
	fields := map[string]any{"version": &s.Version, "updatedAt": &s.UpdatedAt, "limits": &s.Limits, "days": &s.Days, "codexQuota": &s.CodexQuota, "codexQuotaAt": &s.CodexQuotaAt, "claudeQuota": &s.ClaudeQuota, "quotaHistory": &s.QuotaHistory}
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return s, fmt.Errorf("invalid usage cache")
	}

	for d.More() {
		key, err := d.Token()
		if err != nil {
			return s, err
		}
		if key != "files" {
			dest := fields[key.(string)]
			if dest == nil {
				dest = new(json.RawMessage)
			}
			if err := d.Decode(dest); err != nil {
				return s, err
			}
			continue
		}
		tok, err := d.Token()
		if err != nil {
			return s, err
		}
		if tok == nil {
			continue
		}
		if tok != json.Delim('{') {
			return s, fmt.Errorf("invalid usage file index")
		}
		s.Files = map[string]usageFile{}
		for d.More() {
			path, err := d.Token()
			if err != nil {
				return s, err
			}
			var f usageFile
			if err := d.Decode(&f); err != nil {
				return s, err
			}
			f.updateLast()
			f.pack()
			s.Files[path.(string)] = f
		}
		if _, err := d.Token(); err != nil {
			return s, err
		}
	}
	if _, err := d.Token(); err != nil {
		return s, err
	}
	if _, err := d.Token(); err != io.EOF {
		return s, fmt.Errorf("trailing data in usage cache")
	}
	return s, nil
}

func (f *usageFile) updateLast() {
	for _, e := range f.Events {
		if e.Timestamp.After(f.last) {
			f.last = e.Timestamp
		}
	}
}

func (s *usageStore) refreshCodexQuota(now time.Time) {
	s.CodexQuota = codexQuota{}
	s.CodexQuotaAt = time.Time{}
	var path string
	for name, file := range s.Files {
		if file.Provider == "codex" && file.quota().Present && file.QuotaAt.After(now.Add(-24*time.Hour)) && (file.QuotaAt.After(s.CodexQuotaAt) || file.QuotaAt.Equal(s.CodexQuotaAt) && name < path) {
			path = name
			s.CodexQuota = file.quota()
			s.CodexQuotaAt = file.QuotaAt
		}
	}
	if s.CodexQuota.Present {
		s.QuotaHistory = appendQuotaSample(s.QuotaHistory, "codex", "fiveHour", s.CodexQuota.Primary, now)
		s.QuotaHistory = appendQuotaSample(s.QuotaHistory, "codex", "sevenDay", s.CodexQuota.Secondary, now)
	}
}

// The server needs every message ID to deduplicate forks after a parent
// changes or disappears. Keep an immutable, pointer-free block per Claude
// file. It never crosses the disk boundary. Codex already has per-model totals.
func (f *usageFile) pack() {
	if f.Provider != "claude" || len(f.Events) == 0 {
		return
	}
	var b strings.Builder
	b.Grow(len(f.Events) * 52)
	var scratch [binary.MaxVarintLen64]byte
	number := func(n int64) { b.Write(scratch[:binary.PutVarint(scratch[:], n)]) }
	text := func(v string) { number(int64(len(v))); b.WriteString(v) }
	model := ""
	for _, e := range f.Events {
		text(e.ID)
		if model == e.Model {
			number(-1)
		} else {
			text(e.Model)
			model = e.Model
		}
		number(e.Timestamp.Unix())
		number(int64(e.Timestamp.Nanosecond()))
		number(e.Tokens.In)
		number(e.Tokens.CachedIn)
		number(e.Tokens.CacheWrite)
		number(e.Tokens.Out)
	}
	f.packed = b.String()
	f.Events = nil
}

func (f usageFile) events(yield func(usageEvent) bool) {
	for _, e := range f.Events {
		if !yield(e) {
			return
		}
	}
	rest := f.packed
	number := func() int64 {
		n, k := binary.Varint([]byte(rest))
		rest = rest[k:]
		return n
	}
	text := func(n int64) string { v := rest[:n]; rest = rest[n:]; return v }
	model := ""
	for len(rest) > 0 {
		id := text(number())
		if n := number(); n >= 0 {
			model = text(n)
		}
		when := time.Unix(number(), number()).UTC()
		tokens := tokenTotals{number(), number(), number(), number()}
		if !yield(usageEvent{ID: id, Model: model, Timestamp: when, Tokens: tokens}) {
			return
		}
	}
}

// A file can be rotated or end halfway through a record. Only resume
// complete lines with matching first and last blocks. Never persist log text.
type usageCursor struct {
	Boundary string      `json:"boundary"`
	Model    string      `json:"model,omitempty"`
	Tier     string      `json:"tier,omitempty"`
	Total    tokenTotals `json:"total"`
}

func usageBoundary(r io.ReaderAt, end int64) string {
	if end <= 0 {
		return ""
	}
	var buf [8192]byte
	n := min(end, int64(4096))
	if _, err := r.ReadAt(buf[:n], 0); err != nil {
		return ""
	}
	if _, err := r.ReadAt(buf[n:n*2], end-n); err != nil || buf[n*2-1] != '\n' {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(buf[:n*2]))
}
