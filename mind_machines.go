package main

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type machineHistory struct {
	sync.Mutex
	events, samples []object
	last            map[string]object
	failed          int
}

func (h *machineHistory) record(box string, online bool, latency float64, health object, failed int) {
	h.Lock()
	defer h.Unlock()
	if h.last == nil {
		h.last = map[string]object{}
	}
	prev := h.last[box]
	now := time.Now().UnixMilli()
	sample := object{"at": now, "box": box, "online": online, "latencyMs": nil, "cpuPct": nil, "memPct": nil, "diskPct": nil}
	if online {
		if latency > 0 {
			sample["latencyMs"] = latency
		}
		if cpu, ok := health["cpu"].(float64); ok {
			sample["cpuPct"] = cpu
		}
		if disk, ok := health["diskPct"].(float64); ok {
			sample["diskPct"] = disk
		}
		total, _ := health["memTotal"].(float64)
		if used, ok := health["memUsed"].(float64); ok && total > 0 {
			sample["memPct"] = 100 * used / total
		}
	}
	event := func(severity, message string) {
		h.events = append(h.events, object{"at": now, "box": box, "severity": severity, "message": message})
		if len(h.events) > 500 {
			h.events = h.events[1:]
		}
	}
	if prev["online"] != online {
		if online {
			event("info", "Online")
		} else {
			event("warning", "Offline")
		}
	}
	disk, ok := sample["diskPct"].(float64)
	last, _ := prev["diskPct"].(float64)
	if ok && disk >= 90 && last < 90 {
		event("warning", "Disk at least 90% full")
	}
	if ok && disk < 90 && last >= 90 {
		event("info", "Disk below 90%")
	}
	if failed >= 0 && failed != h.failed {
		if failed == 0 {
			event("info", "Services recovered")
		} else {
			event("warning", fmt.Sprintf("Failed services: %d", failed))
		}
		h.failed = failed
	}
	h.samples = append(h.samples, sample)
	if len(h.samples) > 4096 {
		h.samples = h.samples[1:]
	}
	h.last[box] = sample
}

func (a *app) sampleMachines(ctx context.Context) {
	h := &a.machines
	health, _ := a.health.snapshot()
	failed := -1
	if runtime.GOOS == "darwin" {
		if services := a.machineFailures(ctx); services != nil {
			failed = len(services)
		}
	} else if out := command(ctx, 2*time.Second, "systemctl", "list-units", "--type=service", "--state=failed", "--plain", "--no-pager"); out != "" {
		failed = strings.Count(out, ".service ")
	}
	h.record(a.cfg.Host, true, 0, health, failed)
	for _, cfg := range a.cfg.Boxes {
		b := a.readBox(ctx, cfg)
		h.record(b.Name, b.OK, b.Latency, b.Health, -1)
	}
	for _, peer := range a.discoveredDevices(ctx) {
		h.Lock()
		seen := h.last[peer.Name] != nil
		h.Unlock()
		if peer.Boxdeck || seen {
			h.record(peer.Name, peer.Boxdeck, peer.Latency, peer.Health, -1)
		}
	}
}
func (a *app) watchMachines() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		a.sampleMachines(a.ctx)
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *app) machineAPI(w http.ResponseWriter, r *http.Request) {
	events := r.URL.Path == "/api/events"
	key := "samples"
	if events {
		key = "events"
	}
	rows := []object{}
	if a.mind.demo {
		now := time.Now().UnixMilli()
		if events {
			rows = append(rows, object{"at": now - 600000, "box": "Studio", "severity": "info", "message": "Online"})
		} else {
			for i := 59; i >= 0; i-- {
				rows = append(rows, object{"at": now - int64(i)*60000, "box": "Studio", "latencyMs": 2, "online": true, "cpuPct": 14 + i%9, "memPct": 42, "diskPct": 22})
			}
		}
	} else {
		h := &a.machines
		h.Lock()
		if events {
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			if limit <= 0 {
				limit = 50
			}
			for i := len(h.events) - 1; i >= 0 && len(rows) < limit; i-- {
				rows = append(rows, h.events[i])
			}
		} else {
			rows = append(rows, h.samples...)
		}
		h.Unlock()
	}
	jsonReply(w, 200, object{key: rows})
}

func (a *app) costAPI(w http.ResponseWriter, r *http.Request) {
	rows := []object{}
	missing := []string{}
	if a.mind.demo {
		rows = append(rows, object{"machine": "Studio", "model": "Sonnet", "usd": 42})
	} else {
		for _, b := range a.allUsage(r.Context(), 30).Boxes {
			if !b.OK {
				missing = append(missing, b.Name)
				continue
			}
			models := map[string]float64{}
			for _, provider := range b.Providers {
				for _, day := range provider.Days {
					for name, m := range day.Models {
						models[name] += m.CostUSD
					}
				}
			}
			for name, total := range models {
				rows = append(rows, object{"machine": b.Name, "model": name, "usd": total})
			}
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i]["usd"].(float64) > rows[j]["usd"].(float64) })
	}
	jsonReply(w, 200, object{"days": 30, "rows": rows, "unavailable": missing})
}
