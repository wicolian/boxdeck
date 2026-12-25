package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const reviewsPath = "/api/mind/reviews"

type reviewConfig struct {
	Root    string `json:"root"`
	State   string `json:"state"`
	Org     string `json:"org"`
	Login   string `json:"login"`
	MCP     string `json:"t3McpUrl,omitempty"`
	MCPEnv  string `json:"t3McpEnv,omitempty"`
	Watcher string `json:"watcher,omitempty"`
}

var reviewSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,99}$`)
var reviewHead = regexp.MustCompile(`^[0-9a-f]{40}$`)

type reviewFinding struct {
	Number   int     `json:"number"`
	Severity *string `json:"severity"`
	File     *string `json:"file"`
	Text     string  `json:"text"`
}
type reviewRow struct {
	ID               string           `json:"id"`
	Repo             string           `json:"repo"`
	Number           int              `json:"number"`
	URL              string           `json:"url"`
	Title            *string          `json:"title"`
	RequestedBy      *string          `json:"requestedBy"`
	Author           *string          `json:"author"`
	State            string           `json:"state"`
	Since            *int64           `json:"since"`
	Head             *string          `json:"head"`
	HeadPushedAt     *int64           `json:"headPushedAt"`
	Round            *int             `json:"round"`
	Verdict          *string          `json:"verdict"`
	Sentence         *string          `json:"sentence"`
	Findings         []reviewFinding  `json:"findings"`
	ThreadID         *string          `json:"threadId"`
	Reason           *string          `json:"reason"`
	PRState          string           `json:"prState"`
	Draft            bool             `json:"draft"`
	Priority         bool             `json:"priority"`
	ApprovalEligible bool             `json:"approvalEligible"`
	Actions          []string         `json:"actions"`
	Changes          reviewerSettings `json:"changes,omitzero"`
	Plan             *reviewPlan      `json:"plan,omitempty"`
	Used             *reviewRun       `json:"used,omitempty"`
	base, ref        string
	rank             int
}
type reviewList struct {
	Automatic *bool       `json:"automatic,omitempty"`
	T         int64       `json:"t"`
	Enabled   bool        `json:"enabled"`
	Checked   *int64      `json:"checkedAt"`
	Stale     bool        `json:"stale"`
	Running   *bool       `json:"reviewerRunning"`
	Needs     *int        `json:"needsYou"`
	Reviews   []reviewRow `json:"reviews"`
}
type reviewService struct {
	mu           sync.Mutex
	cfg          reviewConfig
	token        string
	run          reviewRunner
	cached       reviewList
	next         time.Time
	failures     int
	limitedUntil time.Time
	watcher      memo[*bool]
	local        *reviewFiles
	remote       []remoteReviewPR
}

func newReviewService(cfg config) *reviewService {
	c := cfg.Reviews
	c.Root = expandHome(c.Root, cfg.home)
	c.State = expandHome(c.State, cfg.home)
	if c.Watcher == "" {
		c.Watcher = "pr-review-watch"
	}
	return &reviewService{cfg: c, run: reviewGH, token: jarvisKey(cfg.home, c.MCPEnv, "T3_MCP_TOKEN")}
}
func (c reviewConfig) enabled() bool {
	return filepath.IsAbs(c.Root) && filepath.IsAbs(c.State) && reviewSlug.MatchString(c.Org) && reviewSlug.MatchString(c.Login)
}
func reviewString(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}
func reviewSince(t int64) *int64 {
	if t <= 0 {
		return nil
	}
	return &t
}
func reviewWatcher(ctx context.Context, unit string) *bool {
	if !reviewSlug.MatchString(unit) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	b, _ := exec.CommandContext(ctx, "systemctl", "--user", "is-active", unit).Output()
	var live bool
	switch strings.TrimSpace(string(b)) {
	case "active", "activating":
		live = true
	case "inactive", "failed", "deactivating":
		live = false
	default:
		return nil
	}
	return &live
}

// A client-supplied identity header cannot stand in for the signed browser session.
func (a *app) reviewOwner(r *http.Request) bool {
	return len(r.Header.Values("Authorization")) == 0 && a.authed(r)
}
func (a *app) serveReviews(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != reviewsPath && !strings.HasPrefix(path, reviewsPath+"/") {
		return false
	}
	if hasDisplayCookie(r) {
		jsonReply(w, 403, object{"error": "Display access only"})
		return true
	}
	list := path == reviewsPath
	read := r.Method == http.MethodGet
	tv, _ := a.tvSession(r)
	owner := a.reviewOwner(r)
	// Session assertions belong to the app proxy. Never accept one from the wire.
	scheme, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if r.Header.Get("Upgrade") != "" || !sameOrigin(r) || strings.EqualFold(scheme, "T3-Session") {
		jsonReply(w, 403, object{"error": "Open the deck and try again."})
		return true
	}
	if !owner && path == reviewsPath+"/settings" {
		jsonReply(w, 403, object{"error": "Sign in as the owner to manage reviews."})
		return true
	}
	if a.unknownDeckCredential(r) || read && !owner && !tv && r.Header.Get("Authorization") == "" {
		jsonReply(w, 401, object{"error": "Sign in again."})
		return true
	}
	if !owner && !(read && list && tv) {
		jsonReply(w, 403, object{"error": "Sign in as the owner to manage reviews."})
		return true
	}
	tail := strings.TrimPrefix(path, reviewsPath+"/")
	if !read {
		if r.Method != "POST" {
			jsonReply(w, 405, object{"error": "Use GET or POST."})
			return true
		}
		if a.mind.demo || !a.reviews.cfg.enabled() {
			jsonReply(w, 403, object{"error": "Review actions are disabled."})
			return true
		}
		a.reviewAction(w, r, tail)
		return true
	}
	if tail == "settings" && owner {
		a.reviewSettingsPage(w, r)
		return true
	}
	data := a.reviewSnapshot(r.Context())
	if !owner {
		jsonReply(w, 200, object{"needsYou": data.Needs})
		return true
	}
	if list {
		jsonReply(w, 200, data)
		return true
	}
	for _, row := range data.Reviews {
		if tail == row.ID {
			jsonReply(w, 200, row)
			return true
		}
	}
	jsonReply(w, 404, object{"error": "This review is no longer in the list."})
	return true
}
func (a *app) voiceReviews(ctx context.Context, out *jarvisReply) {
	out.Intent = "reviews_waiting"
	out.Confidence = 1
	data := a.reviewSnapshot(ctx)
	switch {
	case !data.Enabled:
		out.Say = "Reviews are not set up."
	case data.Stale || data.Needs == nil:
		out.Say = "I can't verify the review queue right now."
	case *data.Needs == 0:
		out.Say = "No reviews need your attention."
		waiting, reviewing := 0, 0
		for _, row := range data.Reviews {
			switch row.State {
			case "waiting":
				waiting++
			case "reviewing":
				reviewing++
			}
		}
		if waiting > 0 || reviewing > 0 {
			out.Say += fmt.Sprintf(" %d queued, %d in review.", waiting, reviewing)
		}
	case *data.Needs == 1:
		out.Say = "One review needs your attention."
	default:
		out.Say = fmt.Sprintf("%d reviews need your attention.", *data.Needs)
	}
}
func (a *app) reviewSnapshot(ctx context.Context) reviewList {
	if a.mind.demo {
		return demoReviews()
	}
	v := a.reviews
	v.mu.Lock()
	defer v.mu.Unlock()
	return a.readReviews(ctx, false)
}

// Caller holds the review lock. Never serve stale action permissions.
func (a *app) readReviews(ctx context.Context, force bool) reviewList {
	v := a.reviews
	now := time.Now()
	empty := reviewList{T: now.UnixMilli(), Reviews: []reviewRow{}}
	if !v.cfg.enabled() {
		return empty
	}
	running := v.watcher.get(3*time.Second, func() *bool { return reviewWatcher(ctx, v.cfg.Watcher) })
	if now.Before(v.limitedUntil) && (force || v.next.IsZero()) {
		return v.stale(running, now)
	}
	if now.Before(v.next) && (!force || v.failures > 0) {
		if v.cached.Stale {
			return v.stale(running, now)
		}
		// A launch or completed stop can change locally during the GitHub TTL.
		if v.local.control != nil {
			local, err := scanReviews(v.cfg, now)
			if err != nil {
				return v.stale(running, now)
			}
			v.local = local
		}
		return a.reviewRows(v.local, v.remote, v.cached.Checked, running, now)
	}
	local, err := scanReviews(v.cfg, now)
	var prs []remoteReviewPR
	var retry time.Time
	if err == nil {
		// The result is shared. One closed page is not a GitHub failure.
		prs, retry, err = v.readGitHub(context.WithoutCancel(ctx), local)
	}
	if retry.After(now) {
		v.limitedUntil = retry
	}
	if err != nil {
		v.failures++
		v.next = now.Add(time.Minute << min(v.failures-1, 4))
		if retry.After(v.next) {
			v.next = retry
		}
		v.cached.Stale = true
		return v.stale(running, now)
	}
	v.failures = 0
	v.next = now.Add(time.Minute)
	if retry.After(v.next) {
		v.next = retry
	}
	v.local, v.remote = local, prs
	v.cached = a.reviewRows(local, prs, reviewSince(now.UnixMilli()), running, now)
	return v.cached
}

// The switch is saved here, so show its current value even without GitHub.
func (v *reviewService) stale(running *bool, now time.Time) reviewList {
	data := staleReviews(v.cached, running, now)
	if state, err := os.OpenRoot(v.cfg.State); err == nil {
		defer state.Close()
		data.Automatic = nil
		if c := readControl(state); c != nil {
			data.Automatic = &c.Automatic
		}
	}
	return data
}

func staleReviews(data reviewList, running *bool, now time.Time) reviewList {
	data.T = now.UnixMilli()
	data.Enabled = true
	data.Stale = true
	data.Running = running
	data.Reviews = append([]reviewRow{}, data.Reviews...)
	for i := range data.Reviews {
		data.Reviews[i].Actions = []string{}
	}
	data.applyWatcher()
	return data
}

func (a *app) reviewRows(local *reviewFiles, prs []remoteReviewPR, checked *int64, running *bool, now time.Time) reviewList {
	data := reviewList{T: now.UnixMilli(), Checked: checked, Enabled: true, Running: running, Reviews: []reviewRow{}}
	if local.control != nil {
		data.Automatic = &local.control.Automatic
	}
	active := a.activeReviews()
	for _, pr := range prs {
		if row, show := a.reviews.makeRow(pr, local, active, now); show {
			a.reviews.addControls(&row, local)
			row.ApprovalEligible = slices.Contains(row.Actions, "approve")
			data.Reviews = append(data.Reviews, row)
		}
	}
	data.applyWatcher()
	return data
}
func (data *reviewList) applyWatcher() {
	if data.Checked == nil {
		return
	}
	needs := 0
	for i := range data.Reviews {
		row := &data.Reviews[i]
		if data.Running != nil && !*data.Running {
			switch row.State {
			case "reviewing":
				row.State = "needsYou"
				row.Reason = reviewString("stopped")
				row.Sentence = reviewString("The reviewer turned off before this review finished.")
			case "waiting":
				row.Reason = reviewString("Starts when the reviewer is on")
			}
		}
		if row.State == "needsYou" {
			needs++
		}
	}
	data.Needs = &needs
	slices.SortFunc(data.Reviews, compareReviews)
}

func compareReviews(a, b reviewRow) int {
	if a.State != b.State {
		order := map[string]int{"needsYou": 1, "reviewing": 2, "waiting": 3, "done": 4, "skipped": 5}
		return order[a.State] - order[b.State]
	}
	if a.State == "waiting" && a.rank != b.rank {
		return a.rank - b.rank
	}
	if a.Since != nil && b.Since != nil && *a.Since != *b.Since {
		if (*a.Since < *b.Since) == (a.State == "waiting") {
			return -1
		}
		return 1
	}
	if (a.Since == nil) != (b.Since == nil) {
		if a.Since == nil {
			return 1
		}
		return -1
	}
	return strings.Compare(a.ID, b.ID)
}
func demoReviews() reviewList {
	now := time.Now().UnixMilli()
	needs, running := 1, true
	data := reviewList{T: now, Checked: &now, Enabled: true, Running: &running, Needs: &needs, Reviews: []reviewRow{}}
	for i, state := range []string{"needsYou", "reviewing", "waiting", "done", "skipped"} {
		n := 101 + i
		row := reviewRow{ID: fmt.Sprintf("sample-%d", n), Repo: "sample", Number: n, URL: fmt.Sprintf("https://example.org/pull/%d", n), Title: reviewString([]string{"Preserve selections on refresh", "Check keyboard navigation", "Sort recent searches", "Restore the last filter", "Simplify chart labels"}[i]), Author: reviewString("Demo author"), State: state, Since: reviewSince(now - int64(i+1)*120000), Head: reviewString(strings.Repeat("a", 40)), PRState: "open", Actions: []string{}}
		row.Repo = []string{"table-kit", "workspace", "search", "filters", "charts"}[i]
		row.Author = reviewString([]string{"row-editor", "keyboard", "quick-find", "workspace", "axis-labels"}[i])
		row.RequestedBy = row.Author
		switch i {
		case 0:
			row.Reason = reviewString("decide")
			row.Verdict = reviewString("changesRequested")
			row.Sentence = reviewString("Refreshing clears the selected rows.")
			row.Findings = []reviewFinding{{1, reviewString("P1"), reviewString("selection.ts"), "Refresh clears the current selection before the new rows arrive."}}
		case 1:
			row.ThreadID = reviewString("t0")
		case 2:
			row.Reason = reviewString("Waiting for a review slot.")
		case 3:
			row.Verdict = reviewString("approved")
			row.Sentence = reviewString("The last filter is restored after reopening the list.")
		}
		data.Reviews = append(data.Reviews, row)
	}
	return data
}
