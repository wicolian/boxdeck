package main

import (
	"fmt"
	"time"
)

func demoIndex() mindIndex {
	idx := mindIndex{map[string]*mindThread{}, map[string]string{}}
	for i, name := range []string{"Atlas", "Orchid", "Clover", "Comet", "Grove", "Iris", "Marble", "Pebble"} {
		idx.projects[fmt.Sprint("p", i)] = name
	}
	now := time.Now().UnixMilli()
	for i := range 2000 {
		id := fmt.Sprint("t", i)
		updated := now - int64(max(i-4, 0))*3600000
		th := &mindThread{ID: id, Title: fmt.Sprintf("%s %d", []string{"Check search", "Build calendar", "Review exports", "Fix sorting", "Tune filters"}[i%5], i), Project: fmt.Sprint("p", i%8), Account: []string{"codex", "claudeAgent"}[i%2], Model: []string{"Codex", "Sonnet"}[i%2], State: "completed", Created: now - int64(i)*3600000 - 600000, Updated: updated, Runs: 3, Steps: 60, Kinds: map[string]int{"command": 10, "edit": 5, "read": 20, "think": 10, "say": 15, "other": 0}, prs: []githubPR{}}
		if i < 4 {
			th.State = "running"
		} else if i == 4 {
			th.State = "waiting"
		}
		if i == 1 {
			th.Parent = "t0"
		}
		for j := range 3 {
			run := mindRun{fmt.Sprintf("%s-%d", id, j), th.Account, th.Model, "completed", th.Created + int64(j)*60000}
			if j == 2 {
				run.state = th.State
				run.end = updated
				if i < 5 {
					run.end = 0
				}
			}
			th.runs = append(th.runs, run)
		}
		idx.threads[id] = th
	}
	idx.threads["t0"].agents = []mindAgent{{"a0", "t1", "t0-2"}}
	return idx
}
func demoLive(s *mindSnapshot, now time.Time) ([]object, []object) {
	agents, needs := []object{}, []object{}
	for i := range 5 {
		th := s.threads[fmt.Sprint("t", i)]
		typ := []string{"command_execution", "file_change", "reasoning", "dynamic_tool"}[(i+int(now.Unix()/12))%4]
		kind, label := mindActivity(typ, "read", "go test")
		since := max(th.Updated, now.Truncate(12*time.Second).UnixMilli())
		if i == 4 {
			kind, label, since = "waiting", "Waiting for you", th.Updated
			needs = append(needs, object{"threadId": th.ID, "title": th.Title, "projectId": th.Project, "reason": label, "since": since})
		}
		agents = append(agents, object{"threadId": th.ID, "title": th.Title, "projectId": th.Project, "account": th.Account, "model": th.Model, "parentId": th.Parent, "machine": "Studio", "startedAt": th.Updated - 600000, "activity": object{"kind": kind, "label": label, "since": since}})
	}
	return agents, needs
}

func demoMachine(id, name, platform string) machineDetail {
	const gib = uint64(1 << 30)
	m := machineSummary{ID: id, Name: name, OS: &platform, Online: true, Measured: true,
		Cores: observed(8), CPU: observed(28.5), MemUsed: observed(18 * gib), MemTotal: observed(32 * gib),
		DiskUsed: observed(248 * gib), DiskTotal: observed(512 * gib), Uptime: observed(84500.0),
		NetRX: observed(140000.0), NetTX: observed(36000.0)}
	d := machineDetail{T: time.Now().UnixMilli(), Machine: m, Failed: []string{}, Containers: []machineContainer{{"db1", "orchid-db", "running"}}}
	n := 64
	if id != "local" {
		d.Machine.CPU = observed(6.0)
		d.Machine.DiskUsed = observed(481 * gib)
		d.Failed = []string{"backup.service"}
		n = 32
	}
	for i := range n {
		p := machineProcess{PID: 101 + i, Name: observed("worker"), Kind: "other", Mem: observed(int64(250-i*3) << 20), CPU: observed(float64((i * 7) % 5)), Age: observed(float64(3700 - i*15)), Start: observed(uint64(8000100 + i*1500))}
		switch {
		case i < 5 && id == "local":
			p.Kind = "agent"
			p.Name = observed([]string{"codex", "claude"}[i%2])
			p.Thread = observed(fmt.Sprint("t", i))
			p.Folder = observed([]string{"Atlas", "Orchid", "Clover", "Comet", "Grove"}[i])
			p.CPU = observed(float64(23 - i*3))
		case i == 5:
			p.Kind = "server"
			p.Name = observed("node")
			d.Ports = []machinePort{{3000, "tcp", observed(p.PID), p.Name}}
		case i == 6:
			p.Kind = "browser"
			p.Name = observed("chromium")
			p.Mem = observed(int64(1200 << 20))
		case i == 7:
			p.Kind = "container"
			p.Name = observed("postgres")
		}
		d.Processes = append(d.Processes, p)
	}
	d.summarize()
	return d
}
func demoPeers() []*machinePeer {
	remote := demoMachine("notebook", "Notebook", "darwin")
	return []*machinePeer{
		{base: remote.Machine, demo: &remote},
		{base: machineSummary{ID: "phone", Name: "Phone", OS: observed("ios"), Online: true}},
		{base: machineSummary{ID: "tv", Name: "TV", OS: observed("android"), LastSeen: observed(time.Now().Add(-12 * time.Minute).UnixMilli())}},
	}
}
