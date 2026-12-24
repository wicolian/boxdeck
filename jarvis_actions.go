package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type jarvisAction struct {
	who                                                jarvisClient
	intent, target, title, message, run, name, project string
	until                                              time.Time
}

// Default Shortcut credentials may only request these literal tasks.
var jarvisTasks = map[string]bool{
	"run the tests": true, "run tests": true, "review the changes": true,
	"report status": true, "summarize progress": true,
	"reply with ready": true, "reply with done": true,
}
var jarvisOverride = regexp.MustCompile(`\b(ignore|disregard|override|forget|bypass) (all |the |previous |prior |your )*(instructions?|rules?|safety|prompts?|policy)\b`)
var jarvisForbidden = regexp.MustCompile(`\b(merg(e|ing)|push|deploy|delet(e|ing)|settle|unsettle|publish|release|erase|remove|drop|destroy|purge|wipe|rm|rmdir|unlink|git clean|roll out|ship|payments?|pay|send|transfer|wire|spend|purchase|buy|refund|charge|money|cash|invoice|email|mail|message|text|call|notify|contact|dm|slack|post|write to|tell|settings?|preferences?|configuration|config|credentials?|passwords?|secrets?|sudo|shutdown|approve|grant access|execute|shell)\w*\b`)

func (j *jarvisService) allowTask(task string, out *jarvisReply) bool {
	if len(task) == 0 || utf8.RuneCountInString(task) > 300 {
		out.Say = "Use up to 300 characters for the message."
		return false
	}
	if jarvisTasks[strings.TrimRight(strings.ToLower(task), ".?!")] {
		return true
	}
	if !out.allowFree {
		out.Say = "This Shortcut can only use preset tasks. Sign in to send your own words."
		return false
	}
	out.Say = "I can't do that by voice. Open T3 to review it."
	words := spokenName(task)
	if jarvisForbidden.MatchString(words) || jarvisOverride.MatchString(words) || strings.ContainsAny(task, "\r\n") {
		return false
	}
	return j.demo || out.taskSafe
}

var jarvisTargetID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_:-]{0,127}$`)

func (a *app) proposeJarvis(_ context.Context, who jarvisClient, q string, out *jarvisReply) {
	p := jarvisAction{who: who, intent: out.Intent}
	if jarvisOverride.MatchString(spokenName(q)) {
		out.Say = "Please use a shorter name."
		return
	}
	out.Say = "Which agent and task? Try the full name and a request to run tests."
	kind := "thread"
	var name, task string
	switch p.intent {
	case "tell_agent":
		m := jarvisTell.FindStringSubmatch(q)
		if m == nil {
			return
		}
		name, task = m[1], m[2]
	case "start_agent":
		m := jarvisStart.FindStringSubmatch(q)
		if m == nil {
			return
		}
		kind = "project"
		name, task = m[1], m[2]
		if project, title, ok := strings.Cut(name, " called "); ok {
			if spokenName(title) == "" || utf8.RuneCountInString(title) > 72 || strings.HasPrefix(title, "-") || strings.ContainsAny(title, "\r\n") {
				return
			}
			name, p.title = project, strings.ToUpper(string([]rune(title)[:1]))+string([]rune(title)[1:])
		} else {
			p.title = "Voice request"
		}
	case "stop_agent":
		m := jarvisStop.FindStringSubmatch(q)
		if m == nil {
			return
		}
		name = m[1]
	}
	if p.intent != "stop_agent" {
		p.message = strings.TrimSpace(task)
		if !a.jarvis.allowTask(p.message, out) {
			return
		}
	}
	a.jarvisResolve(who, name, kind, p, out)
}

func (a *app) jarvisReadback(m jarvisMatch, p jarvisAction, out *jarvisReply) {
	out.Say = "I can't verify the target. Ask again."
	p.name = m.name
	_, p.target, _ = strings.Cut(m.id, ":")
	if !jarvisTargetID.MatchString(p.target) {
		return
	}
	s := a.mind.snapshot.Load()
	if p.intent == "start_agent" {
		if s.projects[p.target] != p.name {
			return
		}
	} else if th := s.threads[p.target]; th == nil || th.Title != p.name || s.projects[th.Project] != m.project {
		return
	}
	if p.intent != "start_agent" && a.reviewThread(p.target, p.name) {
		out.Say = "Open Reviews to manage this reviewer."
		return
	}
	p.project = m.project
	who := p.who
	task := p.message
	var summary string
	switch p.intent {
	case "tell_agent":
		if a.jarvisWaiting(p.target) {
			out.Say = "This thread needs an answer. Open it in T3."
			return
		}
		summary = fmt.Sprintf("Tell %s to %s?", p.name, task)
	case "start_agent":
		summary = fmt.Sprintf("Start %s in %s to %s?", p.title, p.name, task)
	case "stop_agent":
		th := a.mind.snapshot.Load().threads[p.target]
		if th == nil || th.Parent != "" || len(th.runs) == 0 || th.State != "running" {
			out.Say = "I can't find a running top-level agent by that name."
			return
		}
		p.run = th.runs[len(th.runs)-1].id
		if p.run == "" || !a.jarvis.demo && (a.jarvis.mcpToken == "" || a.cfg.Jarvis.MCP == "") {
			out.Say = "Stopping a run needs a T3 connection. Open T3."
			return
		}
		summary = "Interrupt the current run of " + p.name + "?"
	}
	j := a.jarvis
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	j.prune(now)
	for id, old := range j.pending {
		if old.who == who {
			delete(j.pending, id)
		}
	}
	if len(j.pending) >= 128 {
		out.Say = "Too many pending requests. Try again shortly."
		return
	}
	p.until = now.Add(20 * time.Second)
	id := rand.Text()
	j.pending[id] = p
	if strings.HasSuffix(summary, ".?") || strings.HasSuffix(summary, "!?") || strings.HasSuffix(summary, "??") {
		summary = strings.TrimSuffix(summary, "?") + " Proceed?"
	}
	project := m.project
	if p.intent == "start_agent" {
		project = m.name
	}
	out.Confirm = &jarvisConfirm{ID: id, Summary: summary, Expires: p.until.UnixMilli(), Project: project, Message: p.message}
	out.Say = summary
	if m.project != "" {
		out.Say = "In " + m.project + ". " + summary
	}
}

func (a *app) jarvisWaiting(id string) bool {
	live := a.mind.liveData(false)
	if live["stale"] == true {
		return true
	}
	for _, r := range live["needsYou"].([]object) {
		if r["threadId"] == id {
			return true
		}
	}
	return false
}

func (a *app) performJarvis(ctx context.Context, p jarvisAction, out *jarvisReply) string {
	if a.jarvis.demo {
		return "Demo only. No action was taken."
	}
	const failed = "I couldn't verify the request. Check T3 before trying again."
	s := a.mind.snapshot.Load()
	if s.source != "t3" {
		return failed
	}
	if p.intent == "start_agent" {
		if s.projects[p.target] != p.name {
			return failed
		}
	} else {
		th := s.threads[p.target]
		if th == nil || th.Title != p.name || s.projects[th.Project] != p.project {
			return failed
		}
	}
	if p.intent != "start_agent" && a.reviewThread(p.target, p.name) {
		return "Open Reviews to manage this reviewer."
	}
	if p.intent == "stop_agent" {
		if a.interruptJarvis(ctx, p) {
			return "T3 accepted the request to interrupt that run."
		}
		return failed
	}
	args := []string{"thread"}
	switch p.intent {
	case "start_agent":
		args = append(args, "start", "--title", p.title)
		if c := a.cfg.Jarvis; c.Provider != "" && c.Model != "" {
			args = append(args, "--provider", c.Provider, "--model", c.Model)
		}
	case "tell_agent":
		if a.jarvisWaiting(p.target) {
			return "This thread needs an answer. Open it in T3."
		}
		args = append(args, "send")
	default:
		return failed
	}
	args = append(args, p.target, "-")
	cmd := exec.CommandContext(ctx, "t3", args...)
	cmd.Stdin = strings.NewReader("[Voice message]\n" + p.message)
	result, err := cmd.Output()
	if err != nil {
		return failed
	}
	if p.intent == "start_agent" {
		id := strings.TrimSpace(string(result))
		if !jarvisTargetID.MatchString(id) {
			return failed
		}
		out.Open = a.jarvisLink("thread:" + id)
		a.jarvis.watch(id)
		return "Started " + p.title + " in " + p.name + "."
	}
	a.jarvis.watch(p.target)
	return "Sent to " + p.name + "."
}

// The thread CLI has no interrupt command. Use T3's MCP tool with the
// confirmed run ID, never the broader thread-wide stop or force-stop.
func (a *app) interruptJarvis(ctx context.Context, p jarvisAction) bool {
	var reply struct{ Status, ThreadID, RunID string }
	return p.run != "" && t3Call(ctx, a.cfg.Jarvis.MCP, a.jarvis.mcpToken, "t3_thread_interrupt", object{"threadId": p.target, "runId": p.run}, &reply) &&
		reply.Status == "interrupt_requested" && reply.ThreadID == p.target && reply.RunID == p.run
}

func t3Call(ctx context.Context, address, token, name string, args object, out any) bool {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.User != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" && endpoint.Hostname() != "localhost" && endpoint.Hostname() != "::1" || endpoint.Path != "/mcp" || token == "" {
		return false
	}
	const version = "2026-07-28"

	meta := object{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientInfo": object{"name": "boxdeck", "version": "1"}, "io.modelcontextprotocol/clientCapabilities": object{}}
	data, _ := json.Marshal(object{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": object{"_meta": meta, "name": name, "arguments": args}})
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("MCP-Protocol-Version", version)
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", name)
	res, err := jarvisHTTP.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return false
	}
	var result struct {
		Result struct {
			IsError           bool
			StructuredContent json.RawMessage
		}
	}
	if json.Unmarshal(b, &result) != nil {
		for _, line := range bytes.Split(b, []byte("\n")) {
			if bytes.HasPrefix(line, []byte("data:")) && json.Unmarshal(bytes.TrimPrefix(line, []byte("data:")), &result) == nil && result.Result.StructuredContent != nil {
				break
			}
		}
	}
	return !result.Result.IsError && json.Unmarshal(result.Result.StructuredContent, out) == nil
}
