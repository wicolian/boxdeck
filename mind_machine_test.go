package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMachineTotalsOnlyForTV(t *testing.T) {
	t.Setenv("BOXDECK_DEMO", "1")
	a := testApp(t)
	a.cfg.ReadOnlyTokens = []string{"bdr_screen"}
	a.tv.data = tvSettings{Show: true, Devices: []tvDevice{{ID: a.sign("tv:screen")}}}
	const path = "/api/mind/machines"
	if request(a, "GET", path, false).Code != 401 {
		t.Fatal("unauthenticated machines")
	}
	w := request(a, "GET", path, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "backup.service") || !strings.Contains(w.Body.String(), "Atlas") {
		t.Fatal("owner missing process and service details")
	}
	for _, cookie := range []bool{false, true} {
		read := func(path string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("GET", path, nil)
			if cookie {
				r.AddCookie(&http.Cookie{Name: "boxdeck_tv", Value: "screen"})
			} else {
				r.Header.Set("Authorization", "Bearer bdr_screen")
			}
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			return w
		}
		w := read(path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"failedServices":1`) {
			t.Fatal("missing TV totals")
		}
		for _, leak := range []string{`"pid"`, `"folder"`, `"port"`, "backup.service", "codex", "Atlas", "chromium"} {
			if strings.Contains(w.Body.String(), leak) {
				t.Errorf("TV exposed %s", leak)
			}
		}
		for _, suffix := range []string{"/local", "/local?summary=1", "/notebook"} {
			if read(path+suffix).Code != 403 {
				t.Errorf("TV allowed %s", suffix)
			}
		}
	}
}

func TestMachineFleetUsesOnlyTrustedPeerAndPreservesMissingData(t *testing.T) {
	a := testApp(t)
	a.live.sampler = fixtureSampler(t)
	t.Setenv("PATH", t.TempDir())
	var reads atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/mind/machines/local" || r.Header.Get("Authorization") != "Bearer example" || r.Method != "GET" {
			t.Errorf("unexpected peer request %s", r.URL.Path)
			w.WriteHeader(403)
			return
		}
		reads.Add(1)
		fmt.Fprint(w, `{"t":42,"machine":{"id":"local","online":true,"measured":true,"cores":8,"memUsed":0,"counts":{"processes":1},"topMem":[{"name":"node --secret","pid":7,"args":"secret","folder":"/secret/project"}]},"processes":[{"pid":7,"name":"node --secret","args":"secret","folder":"/secret/project"}],"ports":[{"pid":7,"port":4321,"name":"node --secret","protocol":"tcp"}]}`)
	}))
	defer peer.Close()
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			fmt.Fprint(w, `{"ok":true}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer old.Close()
	a.cfg.Boxes = []boxConfig{{Name: "Desktop", URL: peer.URL, Token: "example"}, {Name: "Old", URL: old.URL, Token: "example"}}
	a.cfg.FleetToken = "example"
	a.peers.at = time.Now()
	a.peers.devices = []peerDevice{
		{Name: "Denied", OS: "linux", Online: true, Boxdeck: true, URL: peer.URL},
		{Name: "Phone", OS: "iOS", Online: true, Boxdeck: true, StateOK: true, URL: peer.URL},
		{Name: "TV", OS: "android", LastSeen: "2026-01-01T00:00:00Z"},
	}
	const path = "/api/mind/machines"
	w := request(a, "GET", path, true)
	var data struct {
		Machines []machineSummary `json:"machines"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Machines) != 6 || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("unexpected machine list %d", w.Code)
	}
	desktop := data.Machines[1]
	if desktop.ID == "local" || desktop.Name != "Desktop" || !desktop.Measured || desktop.MemUsed == nil || *desktop.MemUsed != 0 || desktop.CPU != nil {
		t.Fatal("lost identity or confused an absent reading with zero")
	}
	for _, m := range data.Machines[2:] {
		if m.Measured || m.CPU != nil || m.MemUsed != nil || m.Counts.Processes != nil || m.TopMem != nil {
			t.Errorf("%s fabricated readings", m.Name)
		}
	}
	if !data.Machines[2].Online || data.Machines[5].Online || data.Machines[5].LastSeen == nil {
		t.Fatal("lost presence on unsupported device")
	}
	for range 2 {
		w = request(a, "GET", path+"/"+desktop.ID, true)
		if w.Code != 200 || strings.Contains(w.Body.String(), "secret") || !strings.Contains(w.Body.String(), `"folder":"project"`) || !strings.Contains(w.Body.String(), `"port":4321`) {
			t.Fatal("remote detail missing or unsafe")
		}
	}
	if w = request(a, "GET", path+"/"+data.Machines[2].ID, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"processes":null`) {
		t.Fatal("old server must return unmeasured detail")
	}
	if request(a, "GET", path+"/unknown", true).Code != 404 || request(a, "POST", path+"/"+desktop.ID, true).Code != 405 {
		t.Fatal("unexpected machine target or write allowed")
	}
	if reads.Load() != 2 {
		t.Fatalf("%d reads, want one summary and one detail", reads.Load())
	}
}

func TestMachineLocalAttributionAndColdCounters(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux procfs and cgroup fixture")
	}
	a := testApp(t)
	a.mind.publish(demoIndex(), "demo")
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/proc/before")); err != nil {
		t.Fatal(err)
	}
	a.live.sampler = newProcSampler(dir, t.TempDir(), a.cfg.home)
	put := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(value), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	put("123/cmdline", "worker\x00--secret\x00")
	put("123/cgroup", "0::/system.slice/docker-123.scope")
	put("123/environ", "SECRET=secret\x00T3CODE_THREAD_ID=t1\x00")
	if err := os.Symlink("/secret/project", filepath.Join(dir, "123", "cwd")); err != nil {
		t.Fatal(err)
	}
	put("ss", "#!/bin/sh\necho 'LISTEN 0 20 *:4321 *:* users:((\"worker\",pid=123,fd=9))'\n")
	put("docker", "#!/bin/sh\nprintf 'a1\\tworker\\trunning\\n'\n")
	put("systemctl", "#!/bin/sh\necho 'job.service loaded failed failed secret'\n")
	w := request(a, "GET", "/api/mind/machines/local", true)
	var d machineDetail
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || len(d.Processes) != 1 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal("unsafe or missing process")
	}
	p := d.Processes[0]
	if p.Start == nil || *p.Start != 1000 || p.Thread == nil || *p.Thread != "t1" || p.Folder == nil || *p.Folder != "project" || p.Kind != "container" {
		t.Fatal("wrong process attribution")
	}
	if p.CPU != nil || d.Machine.CPU != nil || d.Machine.NetRX != nil || d.Machine.DiskTotal != nil || d.Machine.TopCPU != nil {
		t.Fatal("unmeasured values must be null")
	}
	if len(d.Ports) != 1 || d.Ports[0].PID == nil || *d.Ports[0].PID != 123 || len(d.Containers) != 1 || len(d.Failed) != 1 || d.Failed[0] != "job.service" {
		t.Fatal("machine detail incomplete")
	}
}

func TestMachineDetailKeepsEveryProcessAndRanksBothResources(t *testing.T) {
	a := testApp(t)
	t.Setenv("PATH", t.TempDir())
	// One warmed sampler snapshot, including a process beyond the UI table limit.
	a.live.sampler = fixtureSampler(t)
	a.live.sampler.at = time.Now()
	a.live.latest = liveMetrics{Time: time.Now().UnixMilli(), Available: true, procsMeasured: true}
	for i := 1; i <= 1001; i++ {
		a.live.sampler.all = append(a.live.sampler.all, procInfo{PID: i, Start: uint64(i), Name: "worker", Mem: int64(i) * 1024, CPU: float64(1002-i) / 10, cpuMeasured: true})
	}
	w := request(a, "GET", "/api/mind/machines/local", true)
	var d machineDetail
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || len(d.Processes) != 1001 || d.Machine.Counts.Processes == nil || *d.Machine.Counts.Processes != 1001 {
		t.Fatal("process list truncated")
	}
	if len(d.Machine.TopMem) != 5 || len(d.Machine.TopCPU) != 5 {
		t.Fatal("missing top five")
	}
	for i := range 5 {
		if d.Machine.TopMem[i].PID != 1001-i || d.Machine.TopCPU[i].PID != i+1 {
			t.Fatal("incorrect rank")
		}
	}
}

func TestMachineNameFallsBackToPrivateDNSLabel(t *testing.T) {
	rows := machineTargets(config{}, []peerDevice{
		{Name: "LOCALHOST", DNSName: "notebook.fleet.invalid.", Online: true},
		{DNSName: "orchid.fleet.invalid."},
		{Name: "Studio", DNSName: "desktop.fleet.invalid."},
	})
	for i, want := range []string{"notebook", "orchid", "Studio"} {
		if rows[i].base.Name != want {
			t.Errorf("got %q want %q", rows[i].base.Name, want)
		}
	}
}
