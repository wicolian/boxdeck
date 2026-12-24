package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
)

func validPeerToken(token string) bool {
	key, ok := strings.CutPrefix(token, readOnlyTokenPrefix)
	if !ok || len(key) != 64 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

// This listener never constructs the dashboard app or registers its routes.
func servePeer(cfg config) error {
	if !isTailnetIP(cfg.Bind) || len(cfg.ReadOnlyTokens) == 0 {
		return fmt.Errorf("peerOnly requires a Tailscale IPv4 address and a read-only token")
	}
	for _, token := range cfg.ReadOnlyTokens {
		if !validPeerToken(token) {
			return fmt.Errorf("invalid peer read token")
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	cli, err := tailscalePath()
	if err != nil || !slices.Contains(strings.Fields(sh(ctx, cli, "ip", "-4")), cfg.Bind) {
		return fmt.Errorf("peer bind address is not assigned by Tailscale")
	}
	listener, err := net.Listen("tcp4", cfg.address(cfg.Port))
	if err != nil {
		return err
	}
	sampler := &procSampler{root: "/proc", sysRoot: "/sys"}
	server := &http.Server{
		Handler:                      peerHandler(ctx, cfg, sampler),
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            3 * time.Second, WriteTimeout: 5 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if e := server.Shutdown(shutdown); e != nil {
			return server.Close()
		}
		return nil
	}
}

const peerSummaryPath = machinePath + "/local?summary=1"

func peerHandler(serverCtx context.Context, cfg config, sampler *procSampler) http.Handler {
	var cache memo[machineDetail]
	var disk memo[object]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet || r.URL.RequestURI() != peerSummaryPath || r.Header.Get("Upgrade") != "" {
			http.NotFound(w, r)
			return
		}
		token, ok := bearerToken(r)
		if !ok || !strings.HasPrefix(token, readOnlyTokenPrefix) || !tokenMatches(cfg.ReadOnlyTokens, token) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		d := cache.get(4*time.Second, func() machineDetail {
			// A disconnected reader must not cancel the sample shared by later readers.
			ctx, cancel := context.WithTimeout(serverCtx, 2*time.Second)
			defer cancel()
			metrics := sampler.sampleMode(ctx, time.Now(), true)
			root := rootDisk(ctx, &disk)
			m := summaryMetrics(metrics, "", root["total"], root["used"])
			m.Measured = metrics.Available
			return machineDetail{T: metrics.Time, Machine: m}
		})
		// Keep an explicit allowlist even when the dashboard summary grows.
		m := d.Machine
		jsonReply(w, http.StatusOK, object{"t": d.T, "machine": object{
			"id": m.ID, "summaryOnly": true, "os": m.OS, "online": m.Online, "measured": m.Measured,
			"cores": m.Cores, "cpuPct": m.CPU, "memTotal": m.MemTotal, "memUsed": m.MemUsed,
			"diskTotal": m.DiskTotal, "diskUsed": m.DiskUsed, "uptime": m.Uptime, "netRx": m.NetRX, "netTx": m.NetTX,
		}})
	})
}

// A configured summary peer never receives a request for state or usage.
// Ignore any unexpected process, service or port information on the wire.
func readPeerTotals(ctx context.Context, cfg boxConfig) (machineDetail, error) {
	var d machineDetail
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if err := fetchPeerInto(ctx, client, cfg.URL+peerSummaryPath, cfg.Token, &d); err != nil {
		return machineDetail{}, err
	}
	m := d.Machine
	if m.ID != "local" || !m.Online || !m.Measured || !m.SummaryOnly {
		return machineDetail{}, fmt.Errorf("missing peer totals")
	}
	m.TopMem, m.TopCPU, m.Failed, m.Counts = nil, nil, nil, machineCounts{}
	return machineDetail{T: d.T, Machine: m}, nil
}

func peerHealth(m machineSummary) object {
	h := object{}
	if m.Cores != nil {
		h["cores"] = *m.Cores
	}
	if m.CPU != nil {
		h["cpu"] = *m.CPU
	}
	if m.Uptime != nil {
		h["uptime"] = *m.Uptime
	}
	if m.MemTotal != nil && m.MemUsed != nil && *m.MemUsed <= *m.MemTotal {
		h["memTotal"], h["memUsed"], h["memAvail"] = float64(*m.MemTotal), float64(*m.MemUsed), float64(*m.MemTotal-*m.MemUsed)
	}
	if m.DiskTotal != nil && m.DiskUsed != nil && *m.DiskTotal > 0 {
		h["diskTotal"], h["diskUsed"] = float64(*m.DiskTotal), float64(*m.DiskUsed)
		h["diskPct"] = 100 * float64(*m.DiskUsed) / float64(*m.DiskTotal)
	}
	return h
}
