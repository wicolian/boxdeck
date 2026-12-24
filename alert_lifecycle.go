package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (m *alertManager) group(box, rule, subject string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte("boxdeck alert group\x00"))
	_ = json.NewEncoder(mac).Encode([3]string{box, rule, subject})
	return hex.EncodeToString(mac.Sum(nil)[:12])
}

// Old ledgers did not store subjects. Recover the stable IDs from built-in
// alert metadata without introducing a plaintext subject into the store.
func (m *alertManager) legacySubject(a *Alert) string {
	switch a.Rule {
	case "box_unreachable", "box_pressure":
		key := m.boxURLs[a.Box]
		if key == "" {
			key = a.Box
		}
		if a.Rule == "box_pressure" {
			key += ":" + strings.TrimPrefix(a.Body, a.Box+": ")
		}
		return key
	case "agent_needs_you", "agent_stuck", "agent_limit", "agent_done":
		if pane, ok := strings.CutPrefix(a.Link, "#/agents?pane="); ok {
			if v, e := url.PathUnescape(pane); e == nil {
				return v
			}
		}
	case "quota_high":
		if f := strings.Fields(a.Body); len(f) >= 2 {
			return f[0] + ":" + f[1]
		}
	case "process_died":
		if f := strings.Fields(a.Body); len(f) > 1 && f[0] == "PID" {
			return f[1]
		}
		for _, action := range a.Actions {
			if id, ok := strings.CutPrefix(action.Path, "/api/apps/"); ok {
				return "app:" + strings.TrimSuffix(id, "/restart")
			}
		}
	case "probe_failed":
		if name, _, ok := strings.Cut(a.Body, ": "); ok {
			return name
		}
	}
	return a.Title
}

func (m *alertManager) restoreGroups() {
	open := map[string]*Alert{}
	for _, a := range m.alerts {
		if a.Group == "" {
			a.Group = m.group(a.Box, a.Rule, m.legacySubject(a))
			m.migrated = true
		}
		if a.State == "resolved" {
			continue
		}
		if a.Rule == "box_unreachable" && a.Severity == "critical" {
			a.Severity = "warning"
			m.migrated = true
		}
		keep := open[a.Group]
		if keep == nil {
			open[a.Group] = a
			continue
		}
		if a.At.After(keep.At) || a.At.Equal(keep.At) && a.ID > keep.ID {
			keep, a = a, keep
		}
		keep.Count += a.Count
		a.State = "resolved"
		a.SnoozedUntil = nil
		open[keep.Group] = keep
		m.migrated = true
	}
	for _, event := range m.events {
		if e := event.Alert; e != nil && e.Group == "" {
			if a := m.alerts[e.ID]; a != nil {
				e.Group = a.Group
			} else {
				e.Group = m.group(e.Box, e.Rule, m.legacySubject(e))
			}
		}
	}
}

type resolveCounts struct {
	Resolved int `json:"resolved"`
	Already  int `json:"alreadyResolved"`
	Unknown  int `json:"unknown"`
}

// Called with m.mu held. Publish state events only after the single durable
// write. On failure restore both the inbox and the event cursor.
func (m *alertManager) resolveLocked(ids []string) (resolveCounts, error) {
	var counts resolveCounts
	old := map[string]*Alert{}
	n, next := len(m.events), m.nextID
	for _, id := range ids {
		a := m.alerts[id]
		if a == nil {
			counts.Unknown++
			continue
		}
		if a.State == "resolved" {
			counts.Already++
			continue
		}
		old[id] = a
		updated := *a
		updated.State = "resolved"
		updated.SnoozedUntil = nil
		m.alerts[id] = &updated
		eventCopy := updated
		m.appendEventLocked("state", &eventCopy, object{"state": "resolved"})
		counts.Resolved++
	}
	if counts.Resolved == 0 && !m.migrated {
		return counts, nil
	}
	if err := m.persistLocked(); err != nil {
		for id, a := range old {
			m.alerts[id] = a
		}
		m.events, m.nextID = m.events[:n], next
		return resolveCounts{}, err
	}
	m.migrated = false
	for _, event := range m.events[n:] {
		m.publishEventLocked(event)
	}
	return counts, nil
}
func (m *alertManager) recoverMatching(match func(*Alert) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id, a := range m.alerts {
		if a.State != "resolved" && match(a) {
			ids = append(ids, id)
		}
	}
	_, _ = m.resolveLocked(ids)
}

func (a *app) resolveAlertsAPI(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, "POST") {
		return
	}
	token, _ := bearerToken(r)
	if _, err := r.Cookie("boxdeck_tv"); err == nil || hasDisplayCookie(r) || strings.HasPrefix(token, "act.") {
		jsonReply(w, 403, object{"error": "Full sign-in required"})
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || len(body.IDs) < 1 || len(body.IDs) > 2000 {
		jsonReply(w, 400, object{"error": "Choose 1 to 2000 alert IDs"})
		return
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(body.IDs))
	for _, id := range body.IDs {
		if strings.TrimSpace(id) == "" {
			jsonReply(w, 400, object{"error": "Use nonempty alert IDs"})
			return
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	m := a.alerts
	m.mu.Lock()
	result, err := m.resolveLocked(ids)
	m.mu.Unlock()
	if err != nil {
		jsonReply(w, 500, object{"error": "Could not save alerts"})
		return
	}
	jsonReply(w, 200, result)
}

// Missing measurements are not evidence of recovery. Agent inventory must
// be scoped to a named machine before absence can close a pane alert.
func (m *alertManager) recoverSnapshot(s alertSnapshot, rules alertRules, active map[string]bool) {
	clear := map[string]bool{}
	pressure := map[string]object{}
	for _, b := range s.Boxes {
		if !b.OK || b.Local {
			continue
		}
		for _, key := range []string{b.URL, b.Name} {
			clear[m.group(b.Name, "box_unreachable", key)] = true
		}
		if len(b.Health) > 0 {
			pressure[b.Name] = b.Health
		}
	}
	for _, p := range s.Processes {
		clear[m.group(s.Box, "process_died", strconv.Itoa(p.PID))] = true
	}
	for _, v := range s.Apps {
		if v.Running {
			clear[m.group(s.Box, "process_died", "app:"+v.ID)] = true
		}
	}
	m.recoverMatching(func(a *Alert) bool {
		switch a.Rule {
		case "agent_needs_you", "agent_stuck", "agent_limit":
			return s.Box != "" && s.Box == a.Box && s.Agents != nil && !active[a.Group]
		case "box_pressure":
			h := pressure[a.Box]
			reason := strings.TrimPrefix(a.Body, a.Box+": ")
			switch {
			case strings.HasPrefix(reason, "load "):
				return h["load1"] != nil && numberValue(h["cores"]) > 0 && numberValue(h["load1"]) <= numberValue(h["cores"])*maxFloat(rules.LoadMultiplier, 2)
			case strings.HasPrefix(reason, "disk "):
				return h["diskPct"] != nil && numberValue(h["diskPct"]) <= maxFloat(rules.DiskPercent, 92)
			case strings.HasPrefix(reason, "memory "):
				return numberValue(h["memTotal"]) > 0 && numberValue(h["memAvail"])*100/numberValue(h["memTotal"]) >= maxFloat(rules.MemoryPercent, 10)
			case strings.HasPrefix(reason, "swap "):
				return numberValue(h["swapTotal"]) > 0 && numberValue(h["swapFree"])*100/numberValue(h["swapTotal"]) >= maxFloat(rules.SwapPercent, 10)
			}
			return false
		default:
			return clear[a.Group]
		}
	})
}

// A later poll can fail while the last successful measurement still proves
// recovery. Missing windows are unknown, including a placeholder with no
// utilization or reset. Retain the reset on the alert for disappearing windows.
func (m *alertManager) recoverQuota(s alertSnapshot, rules alertRules) {
	type evidence struct {
		provider, window string
		low              bool
		sampled, reset   int64
	}
	now := m.now().UnixMilli()
	byGroup := map[string]evidence{}
	for _, provider := range []string{"claude", "codex"} {
		q := s.Usage.Providers[provider].Quota
		for label, name := range map[string]string{"5h": "fiveHour", "7d": "sevenDay"} {
			ev := evidence{provider: provider, window: name}
			if q != nil {
				w := q.FiveHour
				if label == "7d" {
					w = q.SevenDay
				}
				ev.sampled = mindTime(q.SampledAt)
				if provider == "codex" && !s.CodexQuotaAt.IsZero() {
					ev.sampled = s.CodexQuotaAt.UnixMilli()
				}
				if w != nil {
					ev.reset = mindTime(w.ResetsAt)
					ev.low = (w.Pct > 0 || ev.reset > 0) && w.Pct <= maxFloat(rules.QuotaPercent, 90) && (q.Error == "" || ev.sampled > 0)
				}
			}
			byGroup[m.group(s.Box, "quota_high", provider+":"+label)] = ev
		}
	}
	m.recoverMatching(func(a *Alert) bool {
		if a.Rule != "quota_high" || a.Box != s.Box {
			return false
		}
		ev, known := byGroup[a.Group]
		if !known {
			return false
		}
		at := a.At.UnixMilli()
		expired := func(reset int64) bool { return reset > at && reset <= now }
		clear := expired(a.QuotaResetAt) || expired(ev.reset) || ev.low && (ev.sampled == 0 || ev.sampled > at && ev.sampled <= now)
		if !clear && a.QuotaResetAt == 0 {
			// Old alerts only have the group. Find the last observation of that
			// window at or before the alert, never a later unrelated reset.
			for i := len(s.QuotaHistory) - 1; i >= 0; i-- {
				q := s.QuotaHistory[i]
				if q.Provider != ev.provider || q.Window != ev.window || q.At.After(a.At) {
					continue
				}
				clear = q.Pct > maxFloat(rules.QuotaPercent, 90) && expired(mindTime(q.ResetsAt))
				break
			}
		}
		if clear {
			delete(m.conditions, "quota:"+a.Group)
		}
		return clear
	})
}
