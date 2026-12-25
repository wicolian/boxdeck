package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// The only source of candidate IDs is the local Mind snapshot. A label is
// never fed back to the intent classifier or interpolated into a T3 task.
type jarvisMatch struct {
	id, name, project, state string
	score                    int
}
type jarvisPick struct {
	options []jarvisMatch
	action  jarvisAction
	until   time.Time
}

func spokenName(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

func (m jarvisMatch) label() string {
	if m.project != "" {
		return m.name + " in " + m.project
	}
	return m.name
}

func matchSpoken(words []string, label string) int {
	i := 0
	parts := strings.Fields(label)
	for _, word := range parts {
		if word == words[i] {
			i++
			if i == len(words) {
				return len(parts) - len(words)
			}
		}
	}
	return -1
}

func (a *app) jarvisMatches(query, kind string) []jarvisMatch {
	s := a.mind.snapshot.Load()
	terms := strings.Fields(spokenName(query))
	if len(terms) == 0 {
		return nil
	}
	if len(terms) > 1 && terms[len(terms)-1] == "one" {
		terms = terms[:len(terms)-1]
	}
	// Use the ontology index directly. Its substring endpoint caps results at
	// 30 before word ordering and project context can be taken into account.
	s.graphOnce.Do(func() { s.graph = buildMindGraph(s, a.mind.machine) })
	var matches []jarvisMatch
	best := int(^uint(0) >> 1)
	for _, n := range s.graph.nodes {
		if kind != "" && n.Type != kind || n.Type == "run" || n.Type == "agent" && kind == "" {
			continue
		}
		name := strings.Join(strings.Fields(n.Name), " ")
		if name == "" || len(name) > 512 {
			continue
		}
		m := jarvisMatch{id: n.ID, name: name, state: n.State}
		if n.Type == "thread" {
			th := s.threads[strings.TrimPrefix(n.ID, "thread:")]
			m.project = strings.Join(strings.Fields(s.projects[th.Project]), " ")
		}
		words := spokenName(name)
		m.score = matchSpoken(terms, words)
		if m.score < 0 && m.project != "" {
			m.score = matchSpoken(terms, spokenName(m.project)+" "+words)
		}
		if m.score < 0 {
			continue
		}
		if m.score < best {
			best = m.score
		}
		matches = append(matches, m)
	}
	if len(matches) == 0 {
		return nil
	}
	// A full label wins over longer labels. Otherwise offer near ties.
	matches = slices.DeleteFunc(matches, func(m jarvisMatch) bool {
		return m.score > best+2 || best == 0 && m.score != 0
	})
	slices.SortFunc(matches, func(x, y jarvisMatch) int {
		if x.score != y.score {
			return x.score - y.score
		}
		return strings.Compare(x.id, y.id)
	})
	return matches
}

func (a *app) jarvisResolve(who jarvisClient, name, kind string, p jarvisAction, out *jarvisReply) {
	options := a.jarvisMatches(name, kind)
	if len(options) == 1 {
		a.jarvisSelected(options[0], p, out)
		return
	}
	out.Say = "Which one do you mean? Try a longer name or include the project."
	if len(options) < 2 || len(options) > 3 || who.device == "" {
		return
	}
	labels := make([]string, 0, len(options))
	for _, m := range options {
		if slices.Contains(labels, m.label()) {
			return
		}
		labels = append(labels, m.label())
	}
	j := a.jarvis
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	j.prune(now)
	if len(j.picks) >= 128 {
		return
	}
	for id, old := range j.pending {
		if old.who == who {
			delete(j.pending, id)
		}
	}
	j.picks[who] = jarvisPick{options, p, now.Add(20 * time.Second)}
	out.Choices = labels
	out.Say = "Which one?"
	for i, label := range labels {
		out.Say += fmt.Sprintf(" %d. %s.", i+1, label)
	}
}

func (a *app) jarvisSelection(who jarvisClient, q string, out *jarvisReply) bool {
	j := a.jarvis
	j.mu.Lock()
	j.prune(time.Now())
	pick, ok := j.picks[who]
	delete(j.picks, who)
	j.mu.Unlock()
	word := strings.TrimPrefix(spokenName(q), "the ")
	word = strings.TrimPrefix(word, "number ")
	if len(strings.Fields(word)) > 1 {
		word = strings.TrimSuffix(word, " one")
	}
	rank := map[string]int{"one": 1, "first": 1, "1": 1, "1st": 1, "two": 2, "second": 2, "2": 2, "2nd": 2, "three": 3, "third": 3, "3": 3, "3rd": 3}[word]
	if rank == 0 {
		return false
	}
	if !ok || rank > len(pick.options) {
		out.Say = "No matching choice on this device. Ask again."
		return true
	}
	out.Intent = pick.action.intent
	out.Confidence = 1
	a.jarvisSelected(pick.options[rank-1], pick.action, out)
	return true
}

func (a *app) jarvisSelected(m jarvisMatch, p jarvisAction, out *jarvisReply) {
	switch p.intent {
	case "tell_agent", "start_agent", "stop_agent":
		a.jarvisReadback(m, p, out)
		return
	}
	out.Open = a.jarvisLink(m.id)
	out.Say = "I found " + m.label() + "."
	if !strings.HasPrefix(m.id, "thread:") {
		return
	}
	id := strings.TrimPrefix(m.id, "thread:")
	live := a.mind.liveData(false)
	if live["stale"] == true {
		out.Say = "Thread data is out of date."
		return
	}
	state := m.state
	for _, row := range live["agents"].([]object) {
		if row["threadId"] == id {
			state = row["activity"].(object)["label"].(string)
			a.jarvis.watch(id)
			break
		}
	}
	out.Say = m.label() + ". " + state + "."
}
