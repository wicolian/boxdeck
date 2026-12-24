package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type mindLink struct {
	Type string `json:"type"`
	From string `json:"fromId"`
	To   string `json:"toId"`
}
type mindNode struct {
	ID    string     `json:"id"`
	Type  string     `json:"type"`
	Name  string     `json:"name"`
	State string     `json:"state,omitempty"`
	Links []mindLink `json:"links"`
}
type mindGraph struct {
	nodes          map[string]*mindNode
	objects, links map[string]int
}

func (g *mindGraph) add(kind, id, name, state string) string {
	if id == "" {
		return ""
	}
	key := kind + ":" + id
	if g.nodes[key] == nil {
		g.objects[kind]++
		g.nodes[key] = &mindNode{key, kind, name, state, []mindLink{}}
	}
	return key
}
func (g *mindGraph) link(kind, from, to string) {
	a, b := g.nodes[from], g.nodes[to]
	if a == nil || b == nil {
		return
	}
	l := mindLink{kind, from, to}
	a.Links = append(a.Links, l)
	b.Links = append(b.Links, l)
	g.links[kind]++
}

func buildMindGraph(s *mindSnapshot, machine string) *mindGraph {
	g := &mindGraph{map[string]*mindNode{}, map[string]int{"project": 0, "thread": 0, "agent": 0, "run": 0, "account": 0, "model": 0, "machine": 0, "PR": 0}, map[string]int{"contains": 0, "spawned": 0, "ran": 0, "usedAccount": 0, "usedModel": 0, "runsOn": 0, "opened": 0}}
	host := g.add("machine", machine, machine, "")
	for _, t := range s.threads {
		id := g.add("thread", t.ID, t.Title, t.State)
		g.link("contains", g.add("project", t.Project, s.projects[t.Project], ""), id)
		for _, r := range t.runs {
			run := g.add("run", r.id, r.model, r.state)
			g.link("ran", id, run)
			g.link("runsOn", run, host)
			g.link("usedAccount", run, g.add("account", r.account, r.account, ""))
			g.link("usedModel", run, g.add("model", r.model, r.model, ""))
		}
		for _, p := range t.prs {
			g.link("opened", id, g.add("PR", p.URL, fmt.Sprintf("%s #%d", p.Repo, p.Number), ""))
		}
	}
	for _, t := range s.threads {
		g.link("spawned", "thread:"+t.Parent, "thread:"+t.ID)
		for _, a := range t.agents {
			name := a.id
			if child := s.threads[a.child]; child != nil {
				name = child.Title
			}
			agent := g.add("agent", a.id, name, "")
			from := "run:" + a.run
			if g.nodes[from] == nil {
				from = "thread:" + t.ID
			}
			g.link("spawned", from, agent)
			g.link("ran", agent, "thread:"+a.child)
		}
	}
	return g
}

func (a *app) ontology(path, id, q string) (any, int) {
	m := a.mind
	s := m.snapshot.Load()
	s.graphOnce.Do(func() { s.graph = buildMindGraph(s, m.machine) })
	g := s.graph
	switch path {
	case "/api/ontology":
		return object{"objects": g.objects, "links": g.links}, 200
	case "/api/ontology/object":
		n := g.nodes[id]
		if n == nil {
			n = g.nodes["thread:"+id]
		}
		if n == nil {
			return object{"error": "Unknown object"}, 404
		}
		if n.Type == "account" {
			for _, acc := range a.limitAccounts() {
				if acc["id"] == n.Name {
					return struct {
						*mindNode
						Limits object `json:"limits"`
					}{n, acc}, 200
				}
			}
		}
		return n, 200
	case "/api/ontology/search":
		q = strings.ToLower(strings.TrimSpace(q))
		if q == "" {
			return object{"error": "Enter a search term"}, 400
		}
		keys := []string{}
		for key, n := range g.nodes {
			if strings.Contains(strings.ToLower(n.Name+" "+key+" "+n.State), q) {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		out := []*mindNode{}
		for _, key := range keys[:min(len(keys), 30)] {
			out = append(out, g.nodes[key])
		}
		return object{"results": out}, 200
	}
	return object{"error": "Unknown endpoint"}, http.StatusNotFound
}

func (a *app) ontologyTool(path string) func(context.Context, map[string]any) (mcpToolResult, error) {
	return func(_ context.Context, args map[string]any) (mcpToolResult, error) {
		v, status := a.ontology(path, mcpStringArg(args, "id"), mcpStringArg(args, "q"))
		if status != 200 {
			return mcpToolError(v.(object)["error"].(string)), nil
		}
		return mcpJSONResult(v), nil
	}
}
