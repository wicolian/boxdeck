package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Read exactly the owner projection of /api/mind/machines. The machine
// layer can be stacked independently, so consume its JSON contract without
// depending on implementation types or issuing a loopback network request.
type jarvisMachineReader interface {
	machineReadsAPI(http.ResponseWriter, *http.Request, bool)
}
type jarvisMachine struct {
	ID, Name                               string
	Online, Measured                       bool
	CPU                                    *float64 `json:"cpuPct"`
	MemUsed, MemTotal, DiskUsed, DiskTotal *uint64
	Counts                                 struct {
		Agents, Processes, Ports *int
		Failed                   *int `json:"failedServices"`
	}
	TopMem []struct {
		Name *string
		Mem  *int64
	}
}

func (a *app) voiceMachines(ctx context.Context) []jarvisMachine {
	if reader, ok := any(a).(jarvisMachineReader); ok {
		response := a.mcpHandler(ctx, "GET", "/api/mind/machines", nil, func(w http.ResponseWriter, r *http.Request) { reader.machineReadsAPI(w, r, false) })
		var body struct{ Machines []jarvisMachine }
		if response.Status == 200 && json.Unmarshal(response.Body, &body) == nil {
			return body.Machines
		}
		return nil
	}
	// Older decks only know the sampled percentages. Leave missing metrics
	// nil. They cannot prove remote process identities or counts.
	if a.mind.demo {
		total, used := uint64(100), uint64(22)
		return []jarvisMachine{{ID: "local", Name: "Studio", Online: true, Measured: true, DiskTotal: &total, DiskUsed: &used}}
	}
	h := &a.machines
	h.Lock()
	var rows []jarvisMachine
	for name, row := range h.last {
		at, _ := row["at"].(int64)
		m := jarvisMachine{Name: name, Online: row["online"] == true, Measured: time.Since(time.UnixMilli(at)) < 3*time.Minute}
		if name == a.cfg.Host {
			m.ID = "local"
			failed := h.failed
			if failed >= 0 {
				m.Counts.Failed = &failed
			}
		}
		if cpu, ok := row["cpuPct"].(float64); ok {
			m.CPU = &cpu
		}
		if pct, ok := row["diskPct"].(float64); ok && pct >= 0 {
			used, total := uint64(pct*100), uint64(10000)
			m.DiskUsed, m.DiskTotal = &used, &total
		}
		if pct, ok := row["memPct"].(float64); ok && pct >= 0 {
			used, total := uint64(pct*100), uint64(10000)
			m.MemUsed, m.MemTotal = &used, &total
		}
		rows = append(rows, m)
	}
	h.Unlock()
	return rows
}

func jarvisPercent(used, total *uint64) (float64, bool) {
	if used == nil || total == nil || *total == 0 {
		return 0, false
	}
	return 100 * float64(*used) / float64(*total), true
}
func fullestMachine(rows []jarvisMachine) string {
	var worst string
	used := -1.0
	var missing []string
	for _, m := range rows {
		pct, ok := jarvisPercent(m.DiskUsed, m.DiskTotal)
		if !m.Online {
			missing = append(missing, m.Name+" is offline.")
			continue
		}
		if !ok || !m.Measured {
			missing = append(missing, m.Name+" is not measured.")
			continue
		}
		if pct > used {
			worst, used = m.Name, pct
		}
	}
	slices.Sort(missing)
	answer := "No disks measured."
	if worst != "" {
		answer = fmt.Sprintf("%s has the fullest measured disk at %.0f percent.", worst, used)
	}
	if len(missing) > 0 {
		answer += " " + strings.Join(missing[:min(2, len(missing))], " ")
	}
	return answer
}

func (a *app) jarvisMachineQuestion(ctx context.Context, q string, out *jarvisReply) bool {
	if jarvisTell.MatchString(q) || jarvisStart.MatchString(q) || jarvisStop.MatchString(q) {
		return false
	}
	words := spokenName(q)
	memory := strings.Contains(words, "memory") || strings.Contains(words, "ram usage")
	disk := strings.Contains(words, "disk")
	running := strings.Contains(words, "running on") || strings.Contains(words, "working on")
	named := strings.HasPrefix(words, "how is ") || strings.HasPrefix(words, "how s ")
	if !memory && !disk && !running && !named && out.Intent != "machine_health" {
		return false
	}
	rows := a.voiceMachines(ctx)
	var match, local *jarvisMachine
	var matched string
	for i := range rows {
		m := &rows[i]
		if m.ID == "local" {
			local = m
		}
		key := spokenName(m.Name)
		if key != "" && strings.Contains(" "+words+" ", " "+key+" ") {
			if key == matched {
				match = nil
			}
			if len(key) > len(matched) {
				match = m
				matched = key
			}
		}
	}
	if match == nil && named && !memory && !disk && out.Intent != "machine_health" {
		return false
	}
	out.Intent = "machine_health"
	if running {
		out.Intent = "whats_running"
	}
	switch {
	case disk && (strings.Contains(words, "which") || strings.Contains(words, "fullest")):
		out.Say = fullestMachine(rows)
		return true
	case match != nil:
	case matched != "" || running || strings.Contains(words, " on ") || named && !strings.Contains(words, "machine") && !strings.Contains(words, "computer"):
		out.Say = "I don't know which machine that is. Try its full name."
		return true
	default:
		match = local
	}
	if match == nil {
		out.Say = "Machine health is not measured."
		return true
	}
	m := *match
	out.Open = map[string]string{"id": "machine:" + m.ID, "url": "#/machines"}
	switch {
	case !m.Online:
		out.Say = m.Name + " is offline. Current activity is unknown."
	case !m.Measured:
		out.Say = m.Name + " is online. Its activity is not measured."
	case memory && (strings.Contains(words, "what") || strings.Contains(words, "which") || strings.Contains(words, "eating")):
		out.Say = "Memory by process is not measured on " + m.Name + "."
		if len(m.TopMem) > 0 {
			p := m.TopMem[0]
			if p.Mem != nil && p.Name != nil && jarvisName.MatchString(*p.Name) {
				out.Say = fmt.Sprintf("On %s, %s is using the most memory at %.0f megabytes.", m.Name, *p.Name, float64(*p.Mem)/(1024*1024))
			}
		}
	case running:
		var parts, missing []string
		for _, v := range []struct {
			n                *int
			singular, plural string
		}{{m.Counts.Processes, "process", "processes"}, {m.Counts.Agents, "agent", "agents"}, {m.Counts.Ports, "open port", "open ports"}} {
			if v.n == nil {
				missing = append(missing, v.singular)
			} else if *v.n == 1 {
				parts = append(parts, "one "+v.singular)
			} else {
				parts = append(parts, spokenCount(*v.n)+" "+v.plural)
			}
		}
		out.Say = sentenceStart(m.Name) + " has " + spokenList(parts) + "."
		if len(parts) == 0 {
			out.Say = "Activity counts are unavailable on " + m.Name + "."
		} else if len(missing) > 0 {
			out.Say += " I don't have " + spokenList(missing) + " counts."
		}
	default:
		out.Say = m.healthAnswer()
	}
	return true
}

func sentenceStart(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + text[size:]
}

func spokenList(parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	last := len(parts) - 1
	return strings.Join(parts[:last], ", ") + " and " + parts[last]
}

func (m jarvisMachine) healthAnswer() string {
	disk, hasDisk := jarvisPercent(m.DiskUsed, m.DiskTotal)
	memory, hasMemory := jarvisPercent(m.MemUsed, m.MemTotal)
	var lead string
	var rest []string
	// Match the pressure threshold on the Machines screen. Report a
	// missing measurement separately from a measured zero.
	add := func(label string, pct float64, measured bool, suffix string) {
		reading := label + " is not measured"
		if measured {
			reading = fmt.Sprintf("%s is %.0f percent%s", label, pct, suffix)
			if lead == "" && pct >= 90 {
				lead = sentenceStart(m.Name) + "'s " + strings.TrimPrefix(reading, "the ") + "."
				return
			}
		}
		rest = append(rest, reading)
	}
	add("the disk", disk, hasDisk, " full")
	add("memory use", memory, hasMemory, "")
	if m.CPU != nil {
		add("CPU usage", *m.CPU, true, "")
	} else {
		rest = append(rest, "CPU usage is not measured")
	}
	if n := m.Counts.Failed; n != nil && *n > 0 {
		failed := spokenCount(*n) + " services have failed"
		if *n == 1 {
			failed = "one service has failed"
		}
		if lead == "" {
			lead = sentenceStart(failed) + " on " + m.Name + "."
		} else {
			rest = append(rest, failed)
		}
	}
	if lead == "" {
		return "On " + m.Name + ", " + spokenList(rest) + "."
	}
	return lead + " " + sentenceStart(spokenList(rest)) + "."
}
