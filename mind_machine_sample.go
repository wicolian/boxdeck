package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A first sample or an interface reset is not a zero rate.
func networkMeasured(now, prev map[string]ioCounter, seconds float64) bool {
	if seconds <= 0 {
		return false
	}
	for name, v := range now {
		if old, ok := prev[name]; ok && v.Read >= old.Read && v.Write >= old.Write {
			return true
		}
	}
	return false
}

func (a *app) localMachine() machineDetail {
	return a.machineReads.local.get(4*time.Second, func() machineDetail {
		if a.mind.demo {
			return demoMachine("local", "Studio", "linux")
		}
		ctx, cancel := context.WithTimeout(a.ctx, 1500*time.Millisecond)
		defer cancel()
		var d machineDetail
		var listeners []portInfo
		var wg sync.WaitGroup
		wg.Go(func() { listeners = machineListeners(ctx, a.cfg.Hide) })
		wg.Go(func() { d.Containers = machineDocker(ctx) })
		wg.Go(func() { d.Failed = a.machineFailures(ctx) })
		metrics, all := a.live.current()
		var macNames map[int]string
		if runtime.GOOS == "darwin" {
			// Use comm, never the ps args column, even for executables with spaces.
			macNames = macExecutableNames(ctx)
			ids := make([]int, 0, len(all))
			for _, p := range all {
				ids = append(ids, p.PID)
			}
			cwds := darwinCWDs(ctx, ids)
			for i := range all {
				all[i].CWD = tilde(cwds[all[i].PID], a.cfg.home)
			}
		}
		wg.Wait()
		d.T = metrics.Time
		d.Machine = a.machineMetrics(metrics)
		if d.Machine.Name == "" || strings.EqualFold(d.Machine.Name, "localhost") {
			d.Machine.Name = deviceLabel(d.Machine.Name, a.netTailscale(ctx).Self.DNSName)
		}
		a.attachProcesses(&d, metrics, all, listeners, macNames)
		d.summarize()
		return d
	})
}

func (a *app) machineMetrics(metrics liveMetrics) machineSummary {
	health, _ := a.health.snapshot()
	return summaryMetrics(metrics, a.cfg.Host, health["diskTotal"], health["diskUsed"])
}
func summaryMetrics(metrics liveMetrics, name string, diskTotal, diskUsed any) machineSummary {
	m := machineSummary{ID: "local", Name: name, OS: observed(runtime.GOOS), Online: true, Measured: true}
	if metrics.CoreCount > 0 {
		m.Cores = &metrics.CoreCount
	}
	if metrics.cpuMeasured {
		m.CPU = &metrics.CPU
	}
	if metrics.MemTotal > 0 {
		m.MemTotal = &metrics.MemTotal
		if metrics.memMeasured {
			m.MemUsed = &metrics.MemUsed
		}
	}
	if metrics.Uptime > 0 {
		m.Uptime = &metrics.Uptime
	}
	if metrics.netMeasured {
		m.NetRX, m.NetTX = &metrics.NetRX, &metrics.NetTX
	}
	if total, ok := diskTotal.(float64); ok && total > 0 {
		m.DiskTotal = observed(uint64(total))
		if used, ok := diskUsed.(float64); ok && used >= 0 {
			m.DiskUsed = observed(uint64(used))
		}
	}
	return m
}

func (a *app) attachProcesses(d *machineDetail, metrics liveMetrics, all []procInfo, listeners []portInfo, macNames map[int]string) {
	servers := map[int]bool{}
	for _, l := range listeners {
		if l.PID > 0 {
			servers[l.PID] = true
		}
	}
	names := map[int]*string{}
	if metrics.procsMeasured {
		d.Processes = make([]machineProcess, 0, len(all))
		index := a.mind.snapshot.Load()
		for _, p := range all {
			name := p.Name
			if runtime.GOOS == "darwin" {
				name = macNames[p.PID]
			}
			proc := machineProcess{PID: p.PID, Name: machineName(name), Folder: machineFolder(p.CWD), Mem: observed(p.Mem)}
			if p.Start > 0 {
				proc.Start = observed(p.Start)
			}
			if p.cpuMeasured {
				proc.CPU = observed(p.CPU)
			}
			if runtime.GOOS == "darwin" || (metrics.Uptime > 0 && p.Start > 0) {
				proc.Age = observed(p.Age)
			}
			var cgroup string
			if runtime.GOOS == "linux" {
				path := filepath.Join(a.live.sampler.root, strconv.Itoa(p.PID))
				cgroup = readFile(filepath.Join(path, "cgroup"))
				if len(index.threads) > 0 {
					proc.Thread = processThread(path, p.Start, index)
				}
			}
			switch {
			case a.cfg.agentRE != nil && a.cfg.agentRE.MatchString(p.args):
				proc.Kind = "agent"
			case containerGroup(cgroup):
				proc.Kind = "container"
			case browserExecutable(name):
				proc.Kind = "browser"
			case servers[p.PID]:
				proc.Kind = "server"
			default:
				proc.Kind = "other"
			}
			names[p.PID] = proc.Name
			d.Processes = append(d.Processes, proc)
		}
	}
	if listeners != nil {
		d.Ports = []machinePort{}
		for _, l := range listeners {
			port := machinePort{Port: l.Port, Protocol: "tcp", Name: names[l.PID]}
			if l.PID > 0 {
				port.PID = observed(l.PID)
			}
			if port.Name == nil {
				port.Name = machineName(l.Proc)
			}
			d.Ports = append(d.Ports, port)
		}
	}
}

func (d *machineDetail) summarize() {
	m := &d.Machine
	if d.Ports != nil {
		m.Counts.Ports = observed(len(d.Ports))
	}
	if d.Failed != nil {
		m.Failed = d.Failed
		m.Counts.Failed = observed(len(d.Failed))
	}
	if d.Containers != nil {
		m.Counts.Containers = observed(len(d.Containers))
	}
	if d.Processes == nil {
		return
	}
	m.Counts.Processes = observed(len(d.Processes))
	agents := 0
	var cpu, mem []machineProcess
	for _, p := range d.Processes {
		if p.Kind == "agent" {
			agents++
		}
		if p.CPU != nil {
			cpu = append(cpu, p)
		}
		if p.Mem != nil {
			mem = append(mem, p)
		}
	}
	m.Counts.Agents = &agents
	sort.SliceStable(cpu, func(i, j int) bool { return *cpu[i].CPU > *cpu[j].CPU })
	sort.SliceStable(mem, func(i, j int) bool { return *mem[i].Mem > *mem[j].Mem })
	m.TopCPU = slices.Clone(cpu[:min(len(cpu), 5)])
	m.TopMem = slices.Clone(mem[:min(len(mem), 5)])
}

func processThread(path string, start uint64, index *mindSnapshot) *string {
	// Only the explicit launch marker can establish ownership. Never infer it
	// from the working directory, project, command line or another PID.
	env, err := os.ReadFile(filepath.Join(path, "environ"))
	if err != nil {
		return nil
	}
	for entry := range bytes.SplitSeq(env, []byte{0}) {
		id, ok := bytes.CutPrefix(entry, []byte("T3CODE_THREAD_ID="))
		if !ok {
			continue
		}
		if th := index.threads[string(id)]; th != nil {
			stat, err := parseProcStat(readFile(filepath.Join(path, "stat")))
			if err == nil && stat.Start == start && start > 0 {
				return &th.ID
			}
		}
		break
	}
	return nil
}

func browserExecutable(name string) bool {
	switch strings.ToLower(filepath.Base(name)) {
	case "chrome", "google chrome", "google-chrome", "chromium", "chromium-browser", "firefox", "safari", "msedge", "chrome-headless-shell", "headless_shell":
		return true
	}
	return false
}
func containerGroup(group string) bool {
	for _, prefix := range []string{"/docker/", "/docker-", "/kubepods", "/libpod-", "/cri-containerd-"} {
		if strings.Contains(group, prefix) {
			return true
		}
	}
	return false
}
func macExecutableNames(ctx context.Context) map[int]string {
	names := map[int]string{}
	out, err := commandWithTimeout(ctx, time.Second, "ps", "-axo", "pid=,comm=")
	if err != nil {
		return names
	}
	for _, row := range strings.Split(string(out), "\n") {
		pid, name, ok := strings.Cut(strings.TrimSpace(row), " ")
		if ok {
			names[integer(pid)] = filepath.Base(strings.TrimSpace(name))
		}
	}
	return names
}

// Use the same listener parsers and exclusions as the deck. Avoid URL/title
// probes and preserve the difference between command failure and an empty list.
func machineListeners(ctx context.Context, hide []portNumber) []portInfo {
	if runtime.GOOS == "darwin" {
		b, err := commandWithTimeout(ctx, time.Second, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-F", "pcn")
		if err != nil {
			return nil
		}
		return parseLsofListeners(string(b), hide)
	}
	b, err := commandWithTimeout(ctx, time.Second, "ss", "-H", "-ltnp")
	if err != nil {
		return nil
	}
	return parseSS(string(b), hide)
}

func machineDocker(ctx context.Context) []machineContainer {
	const format = "{{.ID}}\t{{.Names}}\t{{.State}}"
	b, err := commandWithTimeout(ctx, time.Second, "docker", "ps", "--format", format)
	if err != nil && runtime.GOOS == "linux" {
		b, err = commandWithTimeout(ctx, time.Second, "sg", "docker", "-c", "docker ps --format '"+format+"'")
	}
	if err != nil {
		return nil
	}
	rows := []machineContainer{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, "\t")
		if len(f) == 3 {
			rows = append(rows, machineContainer{f[0], f[1], f[2]})
		}
	}
	return rows
}

func (a *app) machineFailures(ctx context.Context) []string {
	failed := []string{}
	if runtime.GOOS == "darwin" {
		b, err := commandWithTimeout(ctx, time.Second, "launchctl", "list")
		if err != nil {
			return nil
		}
		installed := a.machineReads.launchLabels.get(time.Minute, func() map[string]bool {
			return installedLaunchLabels(ctx, filepath.Join(a.cfg.home, "Library", "LaunchAgents"), "/Library/LaunchAgents", "/Library/LaunchDaemons")
		})
		if installed == nil {
			return nil
		}
		return parseLaunchFailures(string(b), installed)
	}
	b, err := commandWithTimeout(ctx, time.Second, "systemctl", "list-units", "--type=service", "--state=failed", "--plain", "--no-pager", "--no-legend")
	if err != nil {
		return nil
	}
	for _, row := range strings.Split(string(b), "\n") {
		f := strings.Fields(row)
		if len(f) > 0 && strings.HasSuffix(f[0], ".service") {
			failed = append(failed, f[0])
		}
	}
	return failed
}

func parseLaunchFailures(output string, installed map[string]bool) []string {
	failed := []string{}
	for _, row := range strings.Split(output, "\n") {
		f := strings.Fields(row)
		// Negative status is a signal. A running job may still report an old exit.
		if len(f) == 3 && f[0] == "-" && integer(f[1]) > 0 && !strings.HasPrefix(f[2], "com.apple.") && installed[f[2]] {
			failed = append(failed, f[2])
		}
	}
	return failed
}

// A plist's filename need not match its Label. Ask plutil for just the label
// so binary plists work too and no command arguments enter the sample.
func installedLaunchLabels(ctx context.Context, dirs ...string) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	labels := map[string]bool{}
	foundPlist := false
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".plist") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			// Homebrew agents can be symlinks to regular plist files.
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			foundPlist = true
			b, err := commandWithTimeout(ctx, time.Second, "plutil", "-extract", "Label", "raw", "-expect", "string", "-o", "-", "--", path)
			if ctx.Err() != nil {
				return nil
			}
			if label := strings.TrimSpace(string(b)); err == nil && label != "" {
				labels[label] = true
			}
		}
	}
	// Missing or unsupported plutil must not look like service recovery.
	if foundPlist && len(labels) == 0 {
		return nil
	}
	return labels
}
