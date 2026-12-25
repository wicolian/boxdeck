package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type mindThread struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Project string         `json:"projectId"`
	Account string         `json:"account"`
	Model   string         `json:"model"`
	Parent  string         `json:"parentId"`
	Created int64          `json:"createdAt"`
	Updated int64          `json:"updatedAt"`
	State   string         `json:"state"`
	Runs    int            `json:"runs"`
	Steps   int            `json:"steps"`
	Kinds   map[string]int `json:"kinds"`
	runs    []mindRun
	agents  []mindAgent
	prs     []githubPR
}
type mindRun struct {
	id, account, model, state string
	end                       int64
}
type mindAgent struct{ id, child, run string }
type mindIndex struct {
	threads  map[string]*mindThread
	projects map[string]string
}

func openMind(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(20)"}
	db, err := sql.Open("sqlite", uri.String())
	if err == nil {
		db.SetMaxOpenConns(4)
	}
	return db, err
}

func mindTime(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// Close each cursor before starting another query. In particular never hold a
// read transaction across the history scan on a writer's live WAL.
func mindRows(ctx context.Context, db *sql.DB, q string, visit func(*sql.Rows) error, args ...any) error {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func readIndex(ctx context.Context, db *sql.DB, prev mindIndex) (mindIndex, bool, error) {
	next := mindIndex{map[string]*mindThread{}, map[string]string{}}
	err := mindRows(ctx, db, "SELECT project_id,title FROM projection_projects WHERE deleted_at IS NULL", func(r *sql.Rows) error {
		var id, title string
		if err := r.Scan(&id, &title); err != nil {
			return err
		}
		next.projects[id] = title
		return nil
	})
	if err != nil {
		return prev, false, err
	}
	var dirty []*mindThread
	err = mindRows(ctx, db, `SELECT t.thread_id,t.updated_at,coalesce(c.item_count,0)
 FROM orchestration_v2_projection_threads t LEFT JOIN orchestration_v2_projection_thread_item_counts c USING(thread_id)
 WHERE t.deleted_at IS NULL`, func(r *sql.Rows) error {
		var id, updated string
		var count int
		if err := r.Scan(&id, &updated, &count); err != nil {
			return err
		}
		th := prev.threads[id]
		if th == nil || th.Updated != mindTime(updated) || th.Steps != count {
			th = &mindThread{ID: id, Updated: mindTime(updated), State: "idle", prs: []githubPR{}}
			dirty = append(dirty, th)
		}
		next.threads[id] = th
		return nil
	})
	if err != nil {
		return prev, false, err
	}
	for _, th := range dirty {
		if err := th.load(ctx, db); err != nil {
			return prev, false, err
		}
	}
	changed := prev.threads == nil || len(dirty) > 0 || len(prev.threads) != len(next.threads) || len(prev.projects) != len(next.projects)
	for id, name := range next.projects {
		if prev.projects[id] != name {
			changed = true
		}
	}
	return next, changed, nil
}

func (th *mindThread) load(ctx context.Context, db *sql.DB) error {
	var created, prs string
	err := db.QueryRowContext(ctx, `SELECT title,project_id,created_at,
 coalesce(provider_instance_id,''),coalesce(json_extract(payload_json,'$.modelSelection.model'),''),
 coalesce(json_extract(payload_json,'$.lineage.parentThreadId'),''),coalesce(json_extract(payload_json,'$.pullRequests'),'[]')
 FROM orchestration_v2_projection_threads WHERE thread_id=? AND deleted_at IS NULL`, th.ID).Scan(&th.Title, &th.Project, &created, &th.Account, &th.Model, &th.Parent, &prs)
	if err != nil {
		return err
	}
	th.Created = mindTime(created)
	var refs []struct {
		Repository, URL string
		Number          int
	}
	if err = json.Unmarshal([]byte(prs), &refs); err != nil {
		return err
	}
	for _, ref := range refs {
		if u, e := url.Parse(ref.URL); e == nil && u.Scheme == "https" && u.User == nil && u.Host != "" {
			th.prs = append(th.prs, githubPR{Repo: ref.Repository, Number: ref.Number, URL: ref.URL})
		}
	}
	err = mindRows(ctx, db, `SELECT run_id,coalesce(provider_instance_id,provider),coalesce(json_extract(payload_json,'$.modelSelection.model'),''),status,coalesce(completed_at,'')
 FROM orchestration_v2_projection_runs WHERE thread_id=? ORDER BY ordinal`, func(r *sql.Rows) error {
		var run mindRun
		var end string
		if e := r.Scan(&run.id, &run.account, &run.model, &run.state, &end); e != nil {
			return e
		}
		run.end = mindTime(end)
		th.runs = append(th.runs, run)
		th.Runs++
		th.Account, th.Model, th.State = run.account, run.model, run.state
		return nil
	}, th.ID)
	if err != nil {
		return err
	}
	err = mindRows(ctx, db, `SELECT subagent_id,coalesce(child_thread_id,''),coalesce(run_id,'') FROM orchestration_v2_projection_subagents WHERE thread_id=?`, func(r *sql.Rows) error {
		var a mindAgent
		if e := r.Scan(&a.id, &a.child, &a.run); e != nil {
			return e
		}
		th.agents = append(th.agents, a)
		return nil
	}, th.ID)
	if err != nil {
		return err
	}
	th.Kinds = map[string]int{"command": 0, "edit": 0, "read": 0, "think": 0, "say": 0, "other": 0}
	return mindRows(ctx, db, `SELECT type,count(*) FROM orchestration_v2_projection_turn_items WHERE thread_id=? GROUP BY type`, func(r *sql.Rows) error {
		var typ string
		var n int
		if e := r.Scan(&typ, &n); e != nil {
			return e
		}
		key := map[string]string{"command_execution": "command", "file_change": "edit", "file_search": "read", "web_search": "read", "reasoning": "think", "assistant_message": "say"}[typ]
		if key == "" {
			key = "other"
		}
		th.Kinds[key] += n
		th.Steps += n
		return nil
	}, th.ID)
}

// Only these phrases cross the wire, even for an unrecognised tool.
func mindActivity(typ, tool, title string) (string, string) {
	switch typ {
	case "command_execution":
		if strings.Contains(strings.ToLower(title), " test") {
			return "command", "Running tests"
		}
		return "command", "Running a command"
	case "file_change":
		return "editing", "Editing files"
	case "file_search", "web_search":
		return "searching", "Searching"
	case "assistant_message":
		return "talking", "Writing a reply"
	case "subagent":
		return "delegating", "Delegating work"
	case "dynamic_tool":
		switch strings.ToLower(tool) {
		case "read", "read_file", "view_image":
			return "reading", "Reading"
		case "edit", "write", "apply_patch":
			return "editing", "Editing files"
		case "grep", "glob", "search", "web_search":
			return "searching", "Searching"
		case "delegate_task", "spawn_agent", "agent":
			return "delegating", "Delegating work"
		}
		return "command", "Using a tool"
	}
	return "thinking", "Thinking"
}

const stepFields = `type,updated_at,coalesce(json_extract(payload_json,'$.toolName'),''),coalesce(json_extract(payload_json,'$.title'),'')`

func recentSteps(ctx context.Context, db *sql.DB, id string) ([]object, error) {
	steps := []object{}
	err := mindRows(ctx, db, "SELECT "+stepFields+" FROM orchestration_v2_projection_turn_items WHERE thread_id=? ORDER BY ordinal DESC LIMIT 20", func(r *sql.Rows) error {
		var typ, at, tool, title string
		if err := r.Scan(&typ, &at, &tool, &title); err != nil {
			return err
		}
		kind, label := mindActivity(typ, tool, title)
		steps = append(steps, object{"kind": kind, "label": label, "at": mindTime(at)})
		return nil
	}, id)
	return steps, err
}

func readActive(ctx context.Context, db *sql.DB, machine string) ([]object, []object, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	agents, needs := []object{}, []object{}
	// The status predicate matches T3's partial active-run index.
	err := mindRows(ctx, db, `SELECT t.thread_id,t.title,t.project_id,coalesce(json_extract(t.payload_json,'$.lineage.parentThreadId'),''),
 coalesce(r.provider_instance_id,r.provider),coalesce(json_extract(r.payload_json,'$.modelSelection.model'),''),
 coalesce(json_extract(r.payload_json,'$.startedAt'),r.requested_at),
 coalesce((SELECT created_at FROM orchestration_v2_projection_runtime_requests WHERE thread_id=t.thread_id AND status='pending' LIMIT 1),''),
 coalesce((SELECT updated_at FROM orchestration_v2_projection_turn_items WHERE thread_id=t.thread_id AND run_id=r.run_id AND status IN ('pending','running','waiting') AND type IN ('secret_request','user_input_request','approval_request') LIMIT 1),''),
 coalesce(i.type,''),coalesce(i.updated_at,''),coalesce(CASE WHEN i.type='dynamic_tool' AND octet_length(i.payload_json)<=32768 THEN json_extract(i.payload_json,'$.toolName') END,''),
 coalesce(CASE WHEN i.type='command_execution' AND octet_length(i.payload_json)<=32768 THEN json_extract(i.payload_json,'$.title') END,'')
 FROM orchestration_v2_projection_runs r JOIN orchestration_v2_projection_threads t USING(thread_id)
 LEFT JOIN orchestration_v2_projection_turn_items i ON i.turn_item_id=(
 SELECT turn_item_id FROM orchestration_v2_projection_turn_items WHERE run_id=r.run_id ORDER BY ordinal DESC LIMIT 1)
 WHERE r.status IN ('queued','preparing','starting','running','waiting') AND t.deleted_at IS NULL ORDER BY r.requested_at`, func(r *sql.Rows) error {
		var id, title, project, parent, account, model, start, request, input, typ, at, tool, step string
		if e := r.Scan(&id, &title, &project, &parent, &account, &model, &start, &request, &input, &typ, &at, &tool, &step); e != nil {
			return e
		}
		kind, label := mindActivity(typ, tool, step)
		if at == "" {
			at = start
		}
		if request == "" {
			request = input
		}
		if request != "" {
			at = request
			kind, label = "waiting", "Waiting for you"
			needs = append(needs, object{"threadId": id, "title": title, "projectId": project, "reason": label, "since": mindTime(at)})
		}
		agents = append(agents, object{"threadId": id, "title": title, "projectId": project, "account": account, "model": model, "parentId": parent, "machine": machine, "startedAt": mindTime(start), "activity": object{"kind": kind, "label": label, "since": mindTime(at)}})
		return nil
	})
	return agents, needs, err
}
