package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const machinePath = "/api/mind/machines"

// These are also the decoding types for fleet responses. Never forward a
// peer's JSON verbatim, or embed procInfo, portInfo or their command metadata.
type machineProcess struct {
	PID    int      `json:"pid"`
	Start  *uint64  `json:"startTicks"`
	Name   *string  `json:"name"`
	Kind   string   `json:"kind"`
	Mem    *int64   `json:"mem"`
	CPU    *float64 `json:"cpu"`
	Age    *float64 `json:"age"`
	Folder *string  `json:"folder"`
	Thread *string  `json:"threadId"`
}
type machinePort struct {
	Port     int     `json:"port"`
	Protocol string  `json:"protocol"`
	PID      *int    `json:"pid"`
	Name     *string `json:"name"`
}
type machineContainer struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}
type machineCounts struct {
	Processes  *int `json:"processes"`
	Agents     *int `json:"agents"`
	Ports      *int `json:"ports"`
	Containers *int `json:"containers"`
	Failed     *int `json:"failedServices"`
}
type machineSummary struct {
	SummaryOnly bool             `json:"summaryOnly,omitempty"`
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	OS          *string          `json:"os"`
	Online      bool             `json:"online"`
	LastSeen    *int64           `json:"lastSeen"`
	Measured    bool             `json:"measured"`
	Cores       *int             `json:"cores"`
	CPU         *float64         `json:"cpuPct"`
	MemUsed     *uint64          `json:"memUsed"`
	MemTotal    *uint64          `json:"memTotal"`
	DiskUsed    *uint64          `json:"diskUsed"`
	DiskTotal   *uint64          `json:"diskTotal"`
	NetRX       *float64         `json:"netRx"`
	NetTX       *float64         `json:"netTx"`
	Uptime      *float64         `json:"uptime"`
	Counts      machineCounts    `json:"counts"`
	Failed      []string         `json:"failedServices"`
	TopMem      []machineProcess `json:"topMem"`
	TopCPU      []machineProcess `json:"topCpu"`
}
type machineDetail struct {
	T          int64              `json:"t"`
	Machine    machineSummary     `json:"machine"`
	Processes  []machineProcess   `json:"processes"`
	Ports      []machinePort      `json:"ports"`
	Containers []machineContainer `json:"containers"`
	Failed     []string           `json:"failedServices"`
}

func observed[T any](x T) *T { return &x }

type machineCache struct {
	local        memo[machineDetail]
	roster       memo[[]*machinePeer]
	launchLabels memo[map[string]bool]
}
type machinePeer struct {
	base            machineSummary
	cfg             boxConfig
	summary, detail memo[machineDetail]
	demo            *machineDetail
}

func machineID(key string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))[:24] }

func (a *app) machinePeers() []*machinePeer {
	return a.machineReads.roster.get(30*time.Second, func() []*machinePeer {
		if a.mind.demo {
			return demoPeers()
		}
		ctx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
		defer cancel()
		return machineTargets(a.cfg, a.discoveredDevices(ctx))
	})
}

func machineTargets(cfg config, devices []peerDevice) []*machinePeer {
	peers := []*machinePeer{}
	configured := map[string]*machinePeer{}
	for _, box := range cfg.Boxes {
		u, err := url.Parse(box.URL)
		if err != nil {
			continue
		}
		key := strings.ToLower(u.Host)
		if configured[key] != nil {
			continue
		}
		p := &machinePeer{base: machineSummary{ID: machineID(box.URL), Name: box.Name}, cfg: box}
		configured[key] = p
		peers = append(peers, p)
	}
	for _, d := range devices {
		name := deviceLabel(d.Name, d.DNSName)
		base := machineSummary{Name: name, Online: d.Online}
		if d.OS != "" {
			base.OS = observed(d.OS)
		}
		if last := mindTime(d.LastSeen); last > 0 {
			base.LastSeen = &last
		}
		var match *machinePeer
		for _, host := range append([]string{d.DNSName, d.Name}, d.IPs...) {
			if host == "" {
				continue
			}
			key := net.JoinHostPort(strings.ToLower(host), "8100")
			if match = configured[key]; match != nil {
				break
			}
		}
		if match != nil {
			match.base.Name = deviceLabel(match.base.Name, d.DNSName)
			match.base.OS, match.base.LastSeen, match.base.Online = base.OS, base.LastSeen, base.Online
			if presenceOnly(d.OS) {
				match.cfg = boxConfig{}
			}
			continue
		}
		key := d.DNSName
		if key == "" {
			key = name + "|" + strings.Join(d.IPs, ",")
		}
		base.ID = machineID("peer:" + key)
		p := &machinePeer{base: base}
		// Health alone is public. Only a successful authenticated state read
		// makes a discovered device eligible for the richer fleet request.
		if d.Online && d.Boxdeck && d.StateOK && cfg.FleetToken != "" && !presenceOnly(d.OS) {
			p.cfg = boxConfig{Name: name, URL: d.URL, Token: cfg.FleetToken}
		}
		peers = append(peers, p)
	}
	return peers
}

func presenceOnly(os string) bool {
	switch strings.ToLower(os) {
	case "android", "ios", "ipados", "tvos", "android tv", "iphone", "tv":
		return true
	}
	return false
}

// The peer path always ends in local, so two decks can list one another
// without recursively asking for each other's fleet.
func (p *machinePeer) read(ctx context.Context, summary bool) machineDetail {
	if p.demo != nil {
		return *p.demo
	}
	if p.cfg.URL == "" {
		return machineDetail{T: time.Now().UnixMilli(), Machine: p.base}
	}
	if p.cfg.SummaryOnly {
		return p.summary.get(4*time.Second, func() machineDetail {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			d, e := readPeerTotals(ctx, p.cfg)
			if e != nil {
				d = machineDetail{T: time.Now().UnixMilli(), Machine: p.base}
			}
			d.Machine.ID, d.Machine.Name, d.Machine.LastSeen = p.base.ID, p.base.Name, p.base.LastSeen
			d.Machine.SummaryOnly = true
			return d
		})
	}
	cache := &p.detail
	path := machinePath + "/local"
	if summary {
		cache = &p.summary
		path += "?summary=1"
	}
	return cache.get(4*time.Second, func() machineDetail {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		var result machineDetail
		err := fetchPeerInto(ctx, client, p.cfg.URL+path, p.cfg.Token, &result)
		m := &result.Machine
		if err != nil || m.ID != "local" || !m.Measured {
			base := p.base
			if !base.Online {
				var health struct {
					OK bool `json:"ok"`
				}
				base.Online = fetchPeerInto(ctx, client, p.cfg.URL+"/api/health", "", &health) == nil && health.OK
			}
			return machineDetail{T: time.Now().UnixMilli(), Machine: base}
		}
		m.ID, m.Name = p.base.ID, p.base.Name
		if m.LastSeen == nil {
			m.LastSeen = p.base.LastSeen
		}
		if m.OS == nil {
			m.OS = p.base.OS
		}
		m.TopMem = m.TopMem[:min(5, len(m.TopMem))]
		m.TopCPU = m.TopCPU[:min(5, len(m.TopCPU))]
		// A peer may send a full path or expose more fields in a later version.
		for _, list := range [][]machineProcess{result.Processes, m.TopMem, m.TopCPU} {
			for i := range list {
				proc := &list[i]
				if proc.Folder != nil {
					proc.Folder = machineFolder(*proc.Folder)
				}
				if proc.Name != nil {
					proc.Name = machineName(*proc.Name)
				}
			}
		}
		for i := range result.Ports {
			port := &result.Ports[i]
			if port.Name != nil {
				port.Name = machineName(*port.Name)
			}
		}
		return result
	})
}

func machineFolder(path string) *string {
	name := filepath.Base(strings.TrimSuffix(path, " (deleted)"))
	if name == "." || name == ".." || name == "/" || name == "~" {
		return nil
	}
	return &name
}
func machineName(raw string) *string {
	words := strings.Fields(raw)
	if len(words) == 0 {
		return nil
	}
	return machineFolder(words[0])
}

func (a *app) machineReadsAPI(w http.ResponseWriter, r *http.Request, tv bool) {
	if r.Method != "GET" && r.Method != "HEAD" {
		jsonReply(w, 405, object{"error": "Use GET"})
		return
	}
	if r.URL.Path != machinePath {
		if tv {
			jsonReply(w, 403, object{"error": "TV access is totals only"})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, machinePath+"/")
		if id == "local" {
			d := a.localMachine()
			if r.URL.Query().Get("summary") == "1" {
				d = machineDetail{T: d.T, Machine: d.Machine}
			}
			jsonReply(w, 200, d)
			return
		}
		for _, p := range a.machinePeers() {
			if p.base.ID == id {
				jsonReply(w, 200, p.read(a.ctx, false))
				return
			}
		}
		jsonReply(w, 404, object{"error": "Unknown machine"})
		return
	}
	peers := a.machinePeers()
	rows := make([]machineSummary, len(peers)+1)
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() { rows[i+1] = p.read(a.ctx, true).Machine })
	}
	rows[0] = a.localMachine().Machine
	wg.Wait()
	if tv {
		for i := range rows {
			rows[i].TopMem = nil
			rows[i].TopCPU = nil
			rows[i].Failed = nil
		}
	}
	jsonReply(w, 200, object{"t": time.Now().UnixMilli(), "machines": rows})
}
