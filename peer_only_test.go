package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPeerOnlyConfig(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"BOXDECK_BIND", "BOXDECK_HOST", "BOXDECK_PASSWORD"} {
		if old, exists := os.LookupEnv(key); exists {
			t.Setenv(key, old)
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := filepath.Join(home, "peer.json")
	load := func(body string) (config, error) {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return loadConfig(path, home)
	}
	token := "bdr_" + strings.Repeat("a", 64)
	for _, body := range []string{
		`{"bind":"100.90.8.7"}`,
		`{"peerOnly":true,"bind":"0.0.0.0"}`,
		`{"peerOnly":true,"bind":"127.0.0.1"}`,
		`{"peerOnly":true,"bind":"192.168.2.3"}`,
		`{"password":"deck","boxes":[{"name":"Fern","url":"http://100.90.8.7:8100","summaryOnly":true,"token":"bd_admin"}]}`,
		`{"password":"deck","boxes":[{"name":"Fern","url":"http://example.invalid:8100","summaryOnly":true,"token":"` + token + `"}]}`,
	} {
		if _, e := load(body); e == nil {
			t.Errorf("accepted unsafe peer configuration %s", body)
		}
	}
	cfg, e := load(`{"peerOnly":true,"bind":"100.90.8.7"}`)
	if e != nil {
		t.Fatal(e)
	}
	if err := serve(cfg); err == nil {
		t.Fatal("started without bearer")
	}
	if e := tokenCommandWithConfig(&cfg, []string{"new"}); e == nil {
		t.Fatal("minted an unrestricted token")
	}
	cfg.ReadOnlyTokens = []string{token}
	if e := saveConfig(cfg); e != nil {
		t.Fatal(e)
	}
	cfg, e = loadConfig(path, home)
	if e != nil || !cfg.PeerOnly || len(cfg.ReadOnlyTokens) != 1 || !strings.HasPrefix(cfg.ReadOnlyTokens[0], "bdr_") {
		t.Fatal("read token did not survive config round trip")
	}
	if _, e := load(`{"password":"deck","boxes":[{"name":"Fern","url":"http://100.90.8.7:8100","summaryOnly":true,"token":"` + cfg.ReadOnlyTokens[0] + `"}]}`); e != nil {
		t.Fatal(e)
	}
	if info, e := os.Stat(path); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("token file permissions")
	}
}

func TestPeerOnlyServerAndHub(t *testing.T) {
	const route = "/api/mind/machines/local?summary=1"
	token := "bdr_" + strings.Repeat("a", 64)
	cfg := config{Host: "private-host", Tokens: []string{"bd_full"}, ReadOnlyTokens: []string{token}}
	sampler := fixtureSampler(t)
	sampler.sampleMode(t.Context(), time.Now().Add(-time.Second), true)
	sampler.root = "testdata/proc/after"
	handler := peerHandler(t.Context(), cfg, sampler)
	for _, tc := range []struct{ method, path, key string }{
		{"GET", route, ""},
		{"GET", route, "bd_full"},
		{"GET", route, "bdr_wrong"},
		{"POST", route, token},
		{"HEAD", route, token},
		{"GET", route + "&summary=0", token},
		{"GET", route + "&token=" + token, ""},
		{"GET", "/api/mind/machines/local", token},
		{"GET", "/api/mind/machines", token},
		{"GET", "/api/state", token},
		{"GET", "/api/usage", token},
		{"GET", "/api/health", token},
		{"GET", "/stream", token},
		{"GET", "/files/", token},
		{"GET", "/term/", token},
		{"GET", "/api/cleanup/preview", token},
		{"POST", "/api/cleanup/run", token},
		{"POST", "/login", token},
		{"GET", "/", token},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.key != "" {
			r.Header.Set("Authorization", "Bearer "+tc.key)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		want := http.StatusNotFound
		if tc.method == "GET" && tc.path == route {
			want = http.StatusUnauthorized
		}
		if w.Code != want {
			t.Errorf("%s %s returned %d, want %d", tc.method, tc.path, w.Code, want)
		}
	}
	r := httptest.NewRequest("GET", route, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Upgrade", "websocket")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code < 400 {
		t.Fatal("allowed upgrade")
	}
	r.Header.Del("Upgrade")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var d machineDetail
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Machine.CPU == nil || *d.Machine.CPU != 50 || d.Machine.MemUsed == nil || *d.Machine.MemUsed != 4000*1024 || d.Machine.NetRX == nil || *d.Machine.NetRX <= 0 {
		t.Fatal("expected machine totals")
	}
	for _, secret := range []string{"worker", "processes", "topMem", "failedServices", "topCpu", "ports", "private-host", "test-user", "pid", "folder", token} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("summary leaked %s", secret)
		}
	}
	if len(sampler.all) > 0 || len(sampler.metadata) > 0 {
		t.Fatal("peer collected process details")
	}
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != route || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("hub requested more than totals")
		}
		reads.Add(1)
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	box := boxConfig{Name: "Fern", URL: srv.URL, Token: token, SummaryOnly: true}
	hub := &app{}
	p := machineTargets(config{Boxes: []boxConfig{box}}, nil)[0]
	for _, summary := range []bool{true, false} {
		d := p.read(t.Context(), summary)
		if d.Machine.Name != "Fern" || !d.Machine.Measured || !d.Machine.SummaryOnly || len(d.Processes) != 0 {
			t.Fatal("hub lost totals or requested detail")
		}
	}
	card := hub.fetchBox(t.Context(), box)
	if !card.OK || card.Health["cpu"] != float64(50) || card.Health["memUsed"] != float64(4000*1024) || reads.Load() != 2 {
		t.Fatal("missing peer totals for history or redundant fetch")
	}
}

func TestPeerTotalsRefuseRedirectAndUnexpectedDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != peerSummaryPath {
			t.Error("hub followed peer redirect")
			return
		}
		if r.Header.Get("Authorization") == "Bearer bdr_redirect" {
			http.Redirect(w, r, "/api/state", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"machine":{"id":"local","measured":true,"online":true,"summaryOnly":true,"cores":4,"topMem":[{"pid":3}],"topCpu":[{"pid":5}],"failedServices":["private.service"],"counts":{"ports":4}},"processes":[{"pid":42}],"ports":[{"port":42}]}`))
	}))
	defer srv.Close()
	box := boxConfig{Name: "Fern", Token: "bdr_redirect", URL: srv.URL, SummaryOnly: true}
	if _, e := readPeerTotals(t.Context(), box); e == nil {
		t.Fatal("accepted redirect")
	}
	box.Token = "bdr_example"
	d, e := readPeerTotals(t.Context(), box)
	if e != nil || d.Machine.Cores == nil || *d.Machine.Cores != 4 || d.Machine.TopCPU != nil || d.Machine.TopMem != nil || d.Machine.Failed != nil || d.Machine.Counts.Ports != nil || d.Processes != nil || d.Ports != nil {
		t.Fatal("expected only totals")
	}
}

func TestPeerDisconnectedReaderDoesNotSpoilSharedSample(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "df"), []byte("#!/bin/sh\necho 'Filesystem 1024-blocks Used Available Use% Mounted on'\necho '/dev/example 1000 400 600 40% /'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	token := "bdr_" + strings.Repeat("b", 64)
	handler := peerHandler(t.Context(), config{ReadOnlyTokens: []string{token}}, fixtureSampler(t))
	req := httptest.NewRequest("GET", peerSummaryPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	disconnected, cancel := context.WithCancel(req.Context())
	cancel()
	handler.ServeHTTP(httptest.NewRecorder(), req.WithContext(disconnected))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	var d machineDetail
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Machine.DiskUsed == nil || *d.Machine.DiskUsed != 409600 {
		t.Fatal("second reader received incomplete disk data after the first reader disconnected")
	}
}
