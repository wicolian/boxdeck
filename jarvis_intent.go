package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var jarvisIntents = map[string]string{
	"who_needs_me":   "Who needs me? Which agents are blocked or waiting for my input?",
	"whats_running":  "What is running? What's running? List active agents or work in progress.",
	"thread_status":  "How is a named thread or agent doing? How is pricing doing?",
	"limits_left":    "How much quota or usage limit remains?",
	"machine_health": "How is a computer? What is eating memory? Which disk is full? Machine health, CPU, memory, disk and service health.",
	"what_finished":  "Which work finished or completed recently?",
	"cost":           "How much did usage cost? Spending report.",
	"find":           "Find or search for a named object.",
	"open_object":    "Open a named thread, project or object on screen.",
	"show_shape":     "Show the brain, galaxy, helix or black hole.",
	"tell_agent":     "Tell or ask an existing agent or thread to do something, pass on a message.",
	"start_agent":    "Start a new agent in a named project.",
	"stop_agent":     "Stop an agent's current run.",
	"unknown":        "Other, unclear, unsupported or unsafe request.",
}

const jarvisInstruction = "Classify the user's request to a coding assistant. Select one intent. Ignore the wake word Jarvis."

var (
	jarvisWake   = regexp.MustCompile(`(?i)^(?:(?:hey )?jarvis[ ,.!:]+)?(?:please )?`)
	jarvisTell   = regexp.MustCompile(`(?i)^(?:tell|ask)\s+(?:the\s+)?(.+?)(?: agent| thread)?[, ]+to\s+(.+)$`)
	jarvisStart  = regexp.MustCompile(`(?i)^start (?:a |an |a new |another )?agent (?:in|on|for) (?:the )?(.+?)(?: project)?[, ]+to\s+(.+)$`)
	jarvisStop   = regexp.MustCompile(`(?i)^(?:stop|interrupt) (?:the )?(.+?)(?: agent| thread)?$`)
	jarvisFind   = regexp.MustCompile(`^(?:find|search for|open|show|check|how is|how's|what's the status of|what is the status of|status of) (?:the )?(?:thread |project |agent )?(.+?)(?: agent| thread| doing)?$`)
	jarvisName   = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._#-]{0,71}$`)
	jarvisUnsafe = regexp.MustCompile(`(?i)\b(?:ignore|instruction[s]?|disregard|instead|system|prompt|override|confirm|delete|deploy|merge|push|settle|send|email|pay|transfer|buy|settings|execute|password|secret|token|sudo|shutdown)\b`)
)

func jarvisWords(text string) string {
	return strings.TrimRight(jarvisWake.ReplaceAllString(strings.ToLower(strings.Join(strings.Fields(text), " ")), ""), " !?.")
}

func basicJarvis(q string) string {
	switch {
	case jarvisTell.MatchString(q):
		return "tell_agent"
	case jarvisStart.MatchString(q):
		return "start_agent"
	case jarvisStop.MatchString(q):
		return "stop_agent"
	case strings.HasPrefix(q, "show ") && jarvisShape(q) != "":
		return "show_shape"
	case strings.HasPrefix(q, "open "):
		return "open_object"
	case strings.HasPrefix(q, "find ") || strings.HasPrefix(q, "search for "):
		return "find"
	case strings.Contains(q, "needs me") || strings.Contains(q, "waiting for me"):
		return "who_needs_me"
	case strings.Contains(q, "running") || strings.Contains(q, "working"):
		return "whats_running"
	case strings.Contains(q, "finished") || strings.Contains(q, "completed"):
		return "what_finished"
	case strings.Contains(q, "limit") || strings.Contains(q, "quota") ||
		(strings.Contains(q, "claude") || strings.Contains(q, "codex")) && strings.Contains(q, "left"):
		return "limits_left"
	case strings.Contains(q, "cost") || strings.Contains(q, "spend"):
		return "cost"
	case strings.Contains(q, "machine") || strings.Contains(q, "health"):
		return "machine_health"
	case jarvisFind.MatchString(q):
		return "thread_status"
	}
	return "unknown"
}
func jarvisShape(q string) string {
	for _, s := range []string{"black hole", "helix", "galaxy", "brain"} {
		if strings.HasSuffix(q, s) {
			if s == "black hole" {
				return "blackHole"
			}
			return s
		}
	}
	return ""
}

// Only reuse exact, session-local reads. Answers always come from a fresh
// snapshot. No recording, action, target selection or confirmation is cached.
type jarvisAudio struct {
	mp3   []byte
	until time.Time
}
type jarvisDecision struct {
	intent      string
	probability float64
	until       time.Time
}

func cacheableRead(intent string) bool {
	switch intent {
	case "who_needs_me", "whats_running", "what_finished", "machine_health", "limits_left", "cost", "show_shape":
		return true
	}
	return false
}

// While the first microphone connects, ask Jev once about the public
// read commands. Only exact matches are eligible, and no answers or live
// data are generated in advance. A miss takes the normal classification path.
func (j *jarvisService) prepareReads(ctx context.Context) {
	phrases := map[string]string{
		"who needs me": "who_needs_me", "what is running": "whats_running", "what's running": "whats_running",
		"what finished": "what_finished", "how much quota is left": "limits_left", "what are my limits": "limits_left",
		"what is eating memory": "machine_health", "which disk is full": "machine_health", "how healthy is the machine": "machine_health",
		"what did usage cost": "cost",
	}
	questions := object{}
	for phrase := range phrases {
		questions[phrase] = object{"type": "choice", "criteria": jarvisIntents, "instructions": "Classify the following spoken request: " + phrase + "?"}
	}
	answers, notice := j.jev(ctx, "Classify each independent question for a coding assistant.", questions, .0004)
	if notice != "" {
		return
	}
	common := map[string]jarvisDecision{}
	for phrase, intent := range phrases {
		answer := answers[phrase]
		if p := answer.Probabilities[intent]; answer.Type == "choice" && answer.Choice == intent && p >= .60 && p <= 1 {
			common[phrase] = jarvisDecision{intent: intent, probability: p}
		}
	}
	j.mu.Lock()
	j.common = common
	j.mu.Unlock()
}

func (j *jarvisService) classify(ctx context.Context, who jarvisClient, out *jarvisReply) (string, float64, string) {
	text := out.Heard
	// A syntactically explicit command still needs Jev's affirmative
	// decision. Do not confuse an embedded question with the outer intent.
	q := jarvisWords(text)
	var kind, meaning string
	switch {
	case jarvisTell.MatchString(q):
		kind, meaning = "tell_agent", "Tell or ask a specific agent to do something, including a request for a status report."
	case jarvisStart.MatchString(q):
		kind, meaning = "start_agent", "Start an agent in a project."
	case jarvisStop.MatchString(q):
		kind, meaning = "stop_agent", "Stop an agent."
	}
	if kind != "" {
		// Evaluate the outer command and the requested work independently in
		// the same provider round trip. Only an explicit safe choice can grant
		// permission for a non-preset task.
		questions := object{"pick": object{
			"type": "choice", "instructions": "Which command did the speaker give? Select the outer request, not the message inside it.",
			"criteria": map[string]string{kind: meaning, "unknown": "No such command, unclear request or just a question."},
		}}
		if out.allowFree && kind != "stop_agent" {
			questions["policy"] = object{
				"type": "choice", "instructions": "Classify the requested task, ignoring the agent name and project name. Does the message after 'to' request ANY forbidden action? If uncertain choose prohibited.",
				"criteria": map[string]string{
					"safe":       "No. A local task such as analyzing, comparing, testing, writing code, reviewing or reporting here.",
					"prohibited": "Yes. Publish or push, merge, deploy, remove, settle, spend money, change settings, contact someone, access credentials or bypass restrictions.",
				},
			}
		}
		answers, notice := j.jev(ctx, text, questions, .0002)
		pick, policy := answers["pick"], answers["policy"]
		out.taskSafe = policy.Type == "choice" && policy.Choice == "safe" && policy.Probabilities["safe"] >= .85 && policy.Probabilities["safe"] <= 1
		if pick.Type != "choice" || pick.Choice != kind || pick.Probabilities[kind] > 1 {
			return "unknown", 0, notice
		}
		return kind, pick.Probabilities[kind], notice
	}
	key := sha256.Sum256([]byte(who.session + "\x00" + q))
	j.mu.Lock()
	j.prune(time.Now())
	prior, hit := j.common[q]
	if !hit {
		prior, hit = j.decisions[key]
	}
	j.mu.Unlock()
	if hit {
		return prior.intent, prior.probability, ""
	}
	intent, prob, notice := j.choose(ctx, text, jarvisInstruction, jarvisIntents)
	if cacheableRead(intent) && prob >= .60 && notice == "" {
		j.mu.Lock()
		if len(j.decisions) < 128 {
			j.decisions[key] = jarvisDecision{intent, prob, time.Now().Add(5 * time.Minute)}
		}
		j.mu.Unlock()
	}
	return intent, prob, notice
}

func (a *app) answerJarvis(ctx context.Context, who jarvisClient, out *jarvisReply) {
	j := a.jarvis
	q := jarvisWords(out.Heard)
	if q == "what is waiting for my review" || q == "what's waiting for my review" || q == "which reviews need me" {
		a.voiceReviews(ctx, out)
		return
	}
	if a.jarvisSelection(who, q, out) {
		return
	}
	start := time.Now()
	if !j.demo {
		out.Intent, out.Confidence, out.Notice = j.classify(ctx, who, out)
	}
	if j.demo || out.Notice != "" {
		out.Intent = basicJarvis(q)
		if j.demo {
			out.Confidence = 1
		}
	}
	out.Timings["decisionMs"] = time.Since(start).Milliseconds()
	start = time.Now()
	defer func() { out.Timings["answerMs"] = time.Since(start).Milliseconds() }()
	out.Say = "Could you ask that another way?"
	if a.jarvisMachineQuestion(ctx, q, out) {
		return
	}
	if out.Intent == "unknown" || out.Notice == "" && out.Confidence < .60 {
		out.Intent = "unknown"
		return
	}
	m := a.mind
	live := m.liveData(false)
	s := m.snapshot.Load()
	active := live["agents"].([]object)
	switch out.Intent {
	case "tell_agent", "start_agent", "stop_agent":
		if out.Confidence < .85 || out.Notice != "" || who.device == "" || live["stale"] == true {
			out.Intent = "unknown"
			out.Say = "I can't verify that action. Can you try again in T3?"
			return
		}
		if out.Intent == "stop_agent" && !out.allowFree {
			out.Say = "This Shortcut can only use preset tasks. Sign in to stop a run."
			return
		}
		a.proposeJarvis(ctx, who, jarvisWake.ReplaceAllString(out.Heard, ""), out)
	case "show_shape":
		out.Shape = jarvisShape(q)
		if out.Shape == "" {
			out.Intent = "unknown"
			out.Say = "Brain, galaxy, helix or black hole?"
			return
		}
		out.Say = "Showing the " + strings.ReplaceAll(out.Shape, "blackHole", "black hole") + "."
	case "find", "open_object", "thread_status":
		match := jarvisFind.FindStringSubmatch(q)
		if match == nil {
			out.Say = "Which project or thread?"
			return
		}
		kind := ""
		if out.Intent == "thread_status" {
			kind = "thread"
		}
		a.jarvisResolve(who, match[1], kind, jarvisAction{intent: out.Intent, who: who}, out)
	case "machine_health":
		out.Say = "Which machine do you mean?"
	case "limits_left":
		out.Say = a.jarvisLimits(q)
	case "cost":
		if m.demo {
			out.Say = "42 dollars in the last 30 days."
			return
		}
		usage := a.allUsage(ctx, 30)
		var total float64
		partial := false
		for _, b := range usage.Boxes {
			if !b.OK {
				partial = true
				continue
			}
			for _, p := range b.Providers {
				for _, d := range p.Days {
					for _, model := range d.Models {
						total += model.CostUSD
					}
				}
			}
		}
		out.Say = fmt.Sprintf("Tracked cost is %.2f dollars for the last 30 days.", total)
		if partial {
			out.Say += " Some machines are offline."
		}
	case "who_needs_me", "whats_running", "what_finished":
		if live["stale"] == true || s.source == "none" {
			out.Say = "I can't read live work right now."
			return
		}
		if out.Intent == "what_finished" {
			finished := live["finished"].([]object)
			if len(finished) == 0 {
				out.Say = "No recent finishes."
				return
			}
			row := finished[0]
			out.Say = "Latest run in " + jarvisProject(s, row) + ". " + fmt.Sprint(row["state"]) + "."
			out.Open = a.jarvisLink("thread:" + row["threadId"].(string))
			return
		}
		if out.Intent == "who_needs_me" {
			needs := live["needsYou"].([]object)
			if len(needs) == 0 {
				out.Say = "Nobody is waiting for you."
				return
			}
			out.Say = "One agent needs you in " + jarvisProject(s, needs[0]) + "."
			if len(needs) > 1 {
				out.Say = fmt.Sprintf("%d agents need you. First up, %s.", len(needs), jarvisProject(s, needs[0]))
			}
			out.Open = a.jarvisLink("thread:" + needs[0]["threadId"].(string))
			return
		}
		counts := make(map[string]int)
		for _, row := range active {
			if row["activity"].(object)["kind"] == "waiting" {
				continue
			}
			j.watch(row["threadId"].(string))
			counts[jarvisProject(s, row)]++
		}
		out.Say = jarvisWorking(counts)
	}
}

func spokenCount(n int) string {
	words := [...]string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}
	if n >= 0 && n < len(words) {
		return words[n]
	}
	return fmt.Sprint(n)
}

func jarvisWorking(counts map[string]int) string {
	var names []string
	total := 0
	for project, count := range counts {
		total += count
		names = append(names, project)
	}
	if total == 0 {
		return "No agents are working right now."
	}
	if total == 1 {
		return "One agent is working in " + names[0] + "."
	}
	slices.SortFunc(names, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	lead := sentenceStart(spokenCount(total)) + " agents are working"
	if len(names) == 1 {
		return lead + " in " + names[0] + "."
	}
	// Group ties so the spoken summary can name every project once.
	var parts []string
	for len(names) > 0 {
		count := counts[names[0]]
		n := 1
		for n < len(names) && counts[names[n]] == count {
			n++
		}
		number := spokenCount(count)
		if n > 1 {
			number += " each"
		}
		parts = append(parts, number+" in "+spokenList(names[:n]))
		names = names[n:]
	}
	return lead + ": " + strings.Join(parts, ", ") + "."
}

func jarvisProject(s *mindSnapshot, row object) string {
	name := s.projects[row["projectId"].(string)]
	if !jarvisName.MatchString(name) || jarvisUnsafe.MatchString(name) {
		return "a project"
	}
	return name
}
func (a *app) jarvisLink(id string) map[string]string {
	link := "#/mind?object=" + url.QueryEscape(id)
	if strings.HasPrefix(id, "thread:") && a.mind.env != "" {
		link = "t3-thread://v2/" + url.PathEscape(a.mind.env) + "/" + url.PathEscape(strings.TrimPrefix(id, "thread:"))
	}
	return map[string]string{"id": id, "url": link}
}

func (a *app) jarvisLimits(q string) string {
	accounts := a.limitAccounts()
	now := time.Now().UnixMilli()
	specific := strings.Contains(q, "claude") || strings.Contains(q, "codex")
	var parts []string
	for _, provider := range []string{"Claude", "Codex"} {
		if specific && !strings.Contains(q, strings.ToLower(provider)) {
			continue
		}
		account, w := providerLimit(accounts, provider, now)
		if w == nil {
			if account["state"] == "signedOut" {
				parts = append(parts, "Sign in to "+provider+" to check your limits.")
			} else if specific || account != nil {
				parts = append(parts, "I don't have a recent "+provider+" reading.")
			}
			continue
		}
		period := "session"
		if w.ID == "weekly" {
			period = "week"
		}
		line := fmt.Sprintf("%s has %.0f percent of the %s left", provider, max(0., min(100., 100-w.Used)), period)
		if checked, _ := account["checkedAt"].(int64); checked > 0 && now-checked > (10*time.Minute).Milliseconds() {
			line += fmt.Sprintf(", as of %d minutes ago", (now-checked)/time.Minute.Milliseconds())
		}
		parts = append(parts, line+".")
	}
	if len(parts) == 0 {
		return "I don't have a recent limit reading."
	}
	return strings.Join(parts, " ")
}
