package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const reviewControlFile = "review-control.json"

type reviewerSettings struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Depth    string `json:"depth,omitempty"`
	Note     string `json:"note,omitempty"`
}
type reviewPlan struct {
	Override reviewerSettings `json:"override,omitzero"`
	Hold     bool             `json:"hold,omitempty"`
	Start    bool             `json:"start,omitempty"`
	Added    bool             `json:"added,omitempty"`
}
type reviewControl struct {
	Version   int                         `json:"version"`
	Automatic bool                        `json:"automatic"`
	Defaults  reviewerSettings            `json:"defaults"`
	Repos     map[string]reviewerSettings `json:"repos"`
	PRs       map[string]reviewPlan       `json:"prs"`
}
type reviewRun struct {
	ThreadID string           `json:"threadId"`
	RunID    string           `json:"runId"`
	Settings reviewerSettings `json:"settings"`
	Override reviewerSettings `json:"override,omitzero"`
	Changes  reviewerSettings `json:"changes,omitzero"`
	Summary  string           `json:"summary,omitempty"`
}

func validReviewNote(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= 2000 && !strings.ContainsRune(s, 0)
}
func (s reviewerSettings) valid(requireModel bool) bool {
	return validReviewNote(s.Note) && slices.Contains([]string{"", "quick", "deep", "local"}, s.Depth) &&
		((s.Model != "" && s.Provider != "") || !requireModel && s.Model == "" && s.Provider == "" && s.Effort == "") &&
		len(s.Provider) <= 128 && len(s.Model) <= 256 && len(s.Effort) <= 64 && !strings.ContainsAny(s.Provider+s.Model+s.Effort, "\x00\r\n")
}
func readControl(state *os.Root) *reviewControl {
	var c reviewControl
	var fields map[string]json.RawMessage
	b := reviewBytes(state, reviewControlFile)
	if json.Unmarshal(b, &fields) != nil || (string(fields["automatic"]) != "true" && string(fields["automatic"]) != "false") ||
		json.Unmarshal(b, &c) != nil || c.Version != 1 || c.Repos == nil || c.PRs == nil || !c.Defaults.valid(true) {
		return nil
	}
	for repo, s := range c.Repos {
		if !reviewSlug.MatchString(repo) || !s.valid(true) {
			return nil
		}
	}
	for ref, p := range c.PRs {
		if !reviewRef.MatchString(ref) || !p.Override.valid(false) || p.Hold && p.Start {
			return nil
		}
	}
	return &c
}
func (c *reviewControl) defaultsFor(ref string) reviewerSettings {
	repo, _, _ := strings.Cut(ref, "#")
	s := c.Defaults
	if x, ok := c.Repos[repo]; ok {
		s = x
	}
	return s
}

func (c *reviewControl) effective(ref string) reviewerSettings {
	s := c.defaultsFor(ref)
	o := c.PRs[ref].Override
	if o.Provider != "" {
		s.Provider, s.Model, s.Effort = o.Provider, o.Model, o.Effort
	}
	if o.Depth != "" {
		s.Depth = o.Depth
	}
	return s
}

func (a *app) reviewSettingsPage(w http.ResponseWriter, r *http.Request) {
	v := a.reviews
	if a.mind.demo || !v.cfg.enabled() {
		jsonReply(w, 403, object{"error": "Review actions are disabled."})
		return
	}
	state, err := os.OpenRoot(v.cfg.State)
	if err != nil {
		jsonReply(w, 503, object{"error": "Check the reviewer connection."})
		return
	}
	defer state.Close()
	c := readControl(state)
	if c == nil {
		jsonReply(w, 409, object{"error": "Connect the queue controls first."})
		return
	}
	models := v.models(r.Context(), r.URL.Query().Get("search"))
	jsonReply(w, 200, object{"models": models, "defaults": c.Defaults, "repos": c.Repos, "automatic": c.Automatic, "org": v.cfg.Org})
}

func (v *reviewService) addControls(row *reviewRow, files *reviewFiles) {
	r := files.records[row.ref]
	if r.timing.Head == *row.Head || row.State == "reviewing" {
		row.Used = r.used
		if r.used != nil {
			row.Changes = r.used.Changes
		}
	}
	if files.control == nil || row.PRState != "open" || row.Draft || row.State == "skipped" || row.Author == nil {
		return
	}
	p := files.control.PRs[row.ref]
	row.Plan = &p
	switch row.State {
	case "reviewing":
		if r.cancelled {
			row.Sentence = reviewString("Posting is blocked. Waiting for the reviewer to stop.")
		} else if row.Used != nil && row.ThreadID != nil && *row.ThreadID == row.Used.ThreadID && row.Used.RunID != "" && r.timing.Finished == 0 {
			row.Actions = append(row.Actions, "message", "stop", "restart")
		}
		return
	case "waiting":
		defaults := files.control.defaultsFor(row.ref)
		diff := p.Override
		if defaults.Provider == diff.Provider {
			diff.Provider = ""
		}
		if defaults.Model == diff.Model {
			diff.Model = ""
		}
		if defaults.Effort == diff.Effort {
			diff.Effort = ""
		}
		if defaults.Depth == diff.Depth {
			diff.Depth = ""
		}
		row.Changes = diff
		switch {
		case p.Hold:
			row.Reason = reviewString("On hold until you start it.")
		case r.blocked != "":
			row.Reason = &r.blocked
		case !p.Start && !files.control.Automatic:
			row.Reason = reviewString("You start these.")
		case p.Start && r.dependency == "":
			row.Reason = reviewString("Starts when a slot opens.")
		}
		row.Actions = append(row.Actions, "edit")
		if !p.Hold {
			row.Actions = append(row.Actions, "hold")
		} else {
			row.Actions = append(row.Actions, "release")
		}
	}
	if !p.Start {
		row.Actions = append(row.Actions, "start")
	}
}

func (a *app) reviewThread(id, title string) bool {
	if reviewThreadTitle.MatchString(title) {
		return true
	}
	if !a.reviews.cfg.enabled() {
		return false
	}
	root, err := os.OpenRoot(a.reviews.cfg.Root)
	if err != nil {
		return true
	}
	defer root.Close()
	return reviewFileTime(root, ".review-threads/"+id) > 0
}

var reviewLink = regexp.MustCompile(`^/([a-zA-Z0-9_.-]+)/([a-zA-Z0-9_.-]+)/pull/([1-9][0-9]{0,8})/?$`)

func (v *reviewService) verifyLink(ctx context.Context, raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.RawPath != "" {
		return ""
	}
	m := reviewLink.FindStringSubmatch(u.Path)
	if m == nil || !strings.EqualFold(m[1], v.cfg.Org) || !reviewSlug.MatchString(m[2]) {
		return ""
	}
	ref := m[2] + "#" + m[3]
	local := &reviewFiles{priority: ref, records: map[string]*reviewRecord{ref: {}}}
	prs, retry, err := v.readGitHub(ctx, local)
	if retry.After(v.limitedUntil) {
		v.limitedUntil = retry
	}
	if err == nil {
		for _, pr := range prs {
			if strings.EqualFold(pr.ref(), ref) && pr.State == "OPEN" && !pr.IsDraft && pr.Author.Login != "" {
				return pr.ref()
			}
		}
	}
	return ""
}

var errQueueChanged = errors.New("The queue changed or is busy. Refresh and try again.")

func (v *reviewService) controlAction(ctx context.Context, action string, row reviewRow, body reviewCommand) error {
	if (action == "message" || action == "stop" || action == "restart") && row.State != "reviewing" {
		return errQueueChanged
	}
	root, err := os.OpenRoot(v.cfg.Root)
	if err != nil {
		return errQueueChanged
	}
	defer root.Close()
	state, err := os.OpenRoot(v.cfg.State)
	if err != nil {
		return errQueueChanged
	}
	defer state.Close()
	lock, err := lockReview(root, ".admission.lock")
	if err != nil {
		return errQueueChanged
	}
	defer lock.Close()
	c := readControl(state)
	if c == nil {
		return errQueueChanged
	}
	ref := row.ref
	repo, _, _ := strings.Cut(ref, "#")
	plan := c.PRs[ref]
	original := plan
	if ref != "" {
		if reviewFileTime(state, "skipped-repos/"+repo) > 0 || reviewFileTime(state, "skipped/"+ref) > 0 {
			return errQueueChanged
		}
		if row.State != "reviewing" {
			claim, err := lockReview(state, "pr-claim-"+strings.Replace(ref, "#", "-", 1))
			if err != nil {
				return errQueueChanged
			}
			defer claim.Close()
		}
	}
	switch action {
	case "automatic":
		if body.Automatic == nil {
			return errQueueChanged
		}
		c.Automatic = *body.Automatic
	case "settings":
		if body.Repo != "" && !reviewSlug.MatchString(body.Repo) {
			return errQueueChanged
		}
		if body.Clear && body.Repo != "" {
			if reason := v.validate(ctx, c.Defaults); reason != "" {
				return errors.New(reason)
			}
			delete(c.Repos, body.Repo)
		} else {
			if body.Settings == nil || !body.Settings.valid(true) {
				return errQueueChanged
			}
			if reason := v.validate(ctx, *body.Settings); reason != "" {
				return errors.New(reason)
			}
			if body.Repo == "" {
				c.Defaults = *body.Settings
			} else {
				c.Repos[body.Repo] = *body.Settings
			}
		}
	case "add":
		plan.Added = true
	case "hold", "release":
		plan.Hold = action == "hold"
		plan.Start = false
	case "edit", "restart", "start":
		if body.Settings == nil || !body.Settings.valid(false) || row.Head == nil || *row.Head != body.Head {
			return errQueueChanged
		}
		plan.Override = *body.Settings
		if action != "edit" {
			plan.Start = true
			plan.Hold = false
		}
		c.PRs[ref] = plan
		if reason := v.validate(ctx, c.effective(ref)); reason != "" {
			return errors.New(reason)
		}
	case "message", "stop":
		if action == "stop" {
			plan.Hold = true
			plan.Start = false
		}
	default:
		return errQueueChanged
	}
	if ref != "" {
		c.PRs[ref] = plan
		if plan == (reviewPlan{}) {
			delete(c.PRs, ref)
		}
	}
	b, err := json.Marshal(c)
	if err != nil || len(b) >= 2<<20 || len(c.PRs) > 120 && ref != "" && original == (reviewPlan{}) && row.State != "reviewing" {
		return errors.New("The review queue is full. Clear unused overrides.")
	}
	if row.State == "reviewing" {
		err = v.liveAction(ctx, root, action, row, body)
		if errors.Is(err, errInterruptUnknown) {
			// A timeout is not permission to start a second run.
			plan = original
			plan.Hold, plan.Start = true, false
			c.PRs[ref] = plan
			b, _ = json.Marshal(c)
		} else if err != nil {
			return err
		}
		if action == "message" {
			return nil
		}
	}
	if reviewReplace(state, reviewControlFile, string(b)+"\n") != nil {
		return errors.New("Could not save the queue. Refresh before trying again.")
	}
	if ref != "" {
		_ = reviewRemove(state, "review-waits/"+ref)
	}
	if reviewTouch(state, "dispatch-wake") != nil {
		return errors.New("Settings saved. Check that the watcher is running.")
	}
	return err
}

var errInterruptUnknown = errors.New("Posting is blocked. T3 did not confirm the stop. Check the review thread.")

func (v *reviewService) liveAction(ctx context.Context, root *os.Root, action string, row reviewRow, cmd reviewCommand) error {
	used := row.Used
	if used == nil || cmd.RunID != used.RunID || cmd.ThreadID != used.ThreadID || !jarvisTargetID.MatchString(used.ThreadID) ||
		(action != "message" && !cmd.Confirm) || action == "message" && (!validReviewNote(cmd.Note) || strings.TrimSpace(cmd.Note) == "") {
		return errQueueChanged
	}
	var timing reviewTiming
	if json.Unmarshal(reviewBytes(root, ".slack/"+row.ID+".timing.json"), &timing) != nil || !reviewSlug.MatchString(timing.Run) || timing.Finished != 0 {
		return errQueueChanged
	}
	dir, receipt := reviewerReceipt(root, row.ref, timing.Run)
	if receipt == nil || receipt.RunID != used.RunID || receipt.ThreadID != used.ThreadID {
		return errQueueChanged
	}
	// The runner holds this lock across its final decision and any GitHub
	// write. A successful stop permanently fences this particular launch.
	lock, err := lockReview(root, dir+"post.lock")
	if err != nil {
		return errQueueChanged
	}
	defer lock.Close()
	if reviewFileTime(root, dir+"posting") != 0 || reviewFileTime(root, dir+"cancelled") != 0 {
		return errQueueChanged
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var live struct {
		Thread struct{ ThreadID, ActiveRunID, Status string }
	}
	args := object{"threadId": used.ThreadID, "limit": 1, "runLimit": 1}
	if !t3Call(ctx, v.cfg.MCP, v.token, "t3_thread_read", args, &live) || live.Thread.ThreadID != used.ThreadID || live.Thread.ActiveRunID != used.RunID {
		return errQueueChanged
	}
	var res struct{ ThreadID, RunID, Delivery, Status string }
	args = object{"threadId": used.ThreadID}
	if action == "message" {
		args["mode"] = "steer"
		args["message"] = "Private review context only. Keep the posting and safety rules unchanged.\n" + cmd.Note
		if live.Thread.Status != "running" || !t3Call(ctx, v.cfg.MCP, v.token, "t3_thread_send", args, &res) || res.Delivery != "steered" || res.RunID != used.RunID || res.ThreadID != used.ThreadID {
			return errors.New("Delivery was not confirmed. Check the review thread before sending again.")
		}
		return nil
	}
	if err := reviewTouch(root, dir+"cancelled"); err != nil {
		return errQueueChanged
	}
	args["runId"] = used.RunID
	if !t3Call(ctx, v.cfg.MCP, v.token, "t3_thread_interrupt", args, &res) || res.Status != "interrupt_requested" || res.ThreadID != used.ThreadID || res.RunID != used.RunID {
		return errInterruptUnknown
	}
	return nil
}
