package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Send GraphQL and review notes through stdin. Never return command output
// or a provider error body to a client.
type reviewRunner func(context.Context, string, []byte) ([]byte, error)

var errReviewUnavailable = errors.New("review data unavailable")

func reviewGH(ctx context.Context, endpoint string, body []byte) ([]byte, error) {
	bin := ghBinary()
	if bin == "" {
		return nil, errReviewUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "api", endpoint, "--input", "-")
	cmd.Stdin = bytes.NewReader(body)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	b, err := cmd.Output()
	if err != nil {
		return nil, errReviewUnavailable
	}
	return b, nil
}

type reviewUser struct{ Login string }
type reviewCommit struct{ OID, PushedDate string }
type reviewDiscussion struct {
	Nodes []struct {
		Author              reviewUser
		CreatedAt, BodyText string
	}
}
type remoteReviewPR struct {
	Comments      reviewDiscussion
	ReviewThreads struct {
		Nodes []struct {
			IsResolved bool
			Comments   reviewDiscussion
		}
	}
	Number                                               int
	Title, URL, State, HeadRefOid, BaseRefName, ClosedAt string
	Author                                               reviewUser
	IsDraft                                              bool
	Repository                                           struct {
		Name  string
		Owner reviewUser
	}
	HeadRef        struct{ Target reviewCommit }
	ReviewRequests struct {
		Nodes []struct{ RequestedReviewer reviewUser }
	}
	TimelineItems struct {
		Nodes []struct {
			CreatedAt         string
			Actor             reviewUser
			RequestedReviewer reviewUser
		}
	}
	Reviews struct {
		Nodes []struct {
			State, SubmittedAt, BodyText string
			Author                       reviewUser
			Commit                       reviewCommit
			Comments                     struct{ Nodes []reviewComment }
		}
	}
}

func (p remoteReviewPR) ref() string { return fmt.Sprintf("%s#%d", p.Repository.Name, p.Number) }
func (p remoteReviewPR) requested(login string) bool {
	for _, request := range p.ReviewRequests.Nodes {
		if strings.EqualFold(request.RequestedReviewer.Login, login) {
			return true
		}
	}
	return false
}
func (p remoteReviewPR) requestTime(login string) int64 {
	var at int64
	for _, e := range p.TimelineItems.Nodes {
		if strings.EqualFold(e.RequestedReviewer.Login, login) {
			at = max(at, reviewStamp(e.CreatedAt))
		}
	}
	return at
}

const reviewFragment = `
fragment row on PullRequest {
 number title url state isDraft headRefOid baseRefName closedAt
 author{login} repository{name owner{login}}
 headRef{target{...on Commit{oid pushedDate}}}
 reviewRequests(first:100){nodes{requestedReviewer{...on User{login}}}}
 timelineItems(last:12,itemTypes:[REVIEW_REQUESTED_EVENT]){nodes{
  ...on ReviewRequestedEvent{createdAt actor{login} requestedReviewer{...on User{login}}}
 }}
 comments(last:8){nodes{author{login} createdAt bodyText}}
 reviewThreads(last:12){nodes{isResolved comments(last:4){nodes{author{login} createdAt bodyText}}}}
 reviews(last:12){nodes{state submittedAt bodyText author{login} commit{oid} comments(first:30){nodes{path bodyText}}}}
}`

// The search supplies new requests. Aliases in the same request revalidate
// local markers, including paused PRs no longer returned by search.
func (v *reviewService) readGitHub(ctx context.Context, local *reviewFiles) ([]remoteReviewPR, time.Time, error) {
	var query strings.Builder
	query.WriteString("query ReviewQueue($org:String!,$search:String!){viewer{login} rateLimit{remaining resetAt} search(type:ISSUE,query:$search,first:100){pageInfo{hasNextPage} nodes{...row}}")
	var refs []string
	now := time.Now()
	for _, ref := range slices.Sorted(maps.Keys(local.records)) {
		r := local.records[ref]
		if !r.candidate(now) && ref != local.priority {
			continue
		}
		repo, n, _ := strings.Cut(ref, "#")
		if local.ignored[repo] {
			continue
		}
		if len(refs) >= 150 {
			return nil, time.Time{}, errReviewUnavailable
		}
		fmt.Fprintf(&query, " p%d:repository(owner:$org,name:%q){pr:pullRequest(number:%s){...row}}", len(refs), repo, n)
		refs = append(refs, ref)
	}
	query.WriteString("}")
	variables := object{"org": v.cfg.Org, "search": fmt.Sprintf("org:%s is:pr is:open draft:false review-requested:%s", v.cfg.Org, v.cfg.Login)}
	// Avoid declaring an unused variable for a fresh installation.
	q := query.String()
	if len(refs) == 0 {
		q = strings.Replace(q, "$org:String!,", "", 1)
		delete(variables, "org")
	}
	payload, _ := json.Marshal(object{"query": q + reviewFragment, "variables": variables})
	b, err := v.run(ctx, "graphql", payload)
	var result struct {
		Data   map[string]json.RawMessage
		Errors []json.RawMessage
	}
	if err != nil || json.Unmarshal(b, &result) != nil {
		return nil, time.Time{}, errReviewUnavailable
	}
	var rate struct {
		Remaining *int
		ResetAt   time.Time
	}
	_ = json.Unmarshal(result.Data["rateLimit"], &rate)
	var retry time.Time
	if rate.Remaining != nil && *rate.Remaining < 2 {
		retry = rate.ResetAt
	}
	var user reviewUser
	var search struct {
		Nodes    []remoteReviewPR
		PageInfo struct{ HasNextPage bool }
	}
	if len(result.Errors) > 0 || json.Unmarshal(result.Data["viewer"], &user) != nil || !strings.EqualFold(user.Login, v.cfg.Login) || json.Unmarshal(result.Data["search"], &search) != nil || search.Nodes == nil || search.PageInfo.HasNextPage {
		return nil, retry, errReviewUnavailable
	}
	all := map[string]remoteReviewPR{}
	for _, pr := range search.Nodes {
		all[pr.ref()] = pr
	}
	for i, ref := range refs {
		var node struct{ PR remoteReviewPR }
		if json.Unmarshal(result.Data[fmt.Sprintf("p%d", i)], &node) != nil || !strings.EqualFold(node.PR.ref(), ref) {
			return nil, retry, errReviewUnavailable
		}
		all[ref] = node.PR
	}
	var prs []remoteReviewPR
	for ref, pr := range all {
		if !strings.EqualFold(pr.Repository.Owner.Login, v.cfg.Org) || !reviewRef.MatchString(ref) || !reviewHead.MatchString(pr.HeadRefOid) || !slices.Contains([]string{"OPEN", "MERGED", "CLOSED"}, pr.State) {
			return nil, retry, errReviewUnavailable
		}
		if !local.ignored[pr.Repository.Name] {
			prs = append(prs, pr)
		}
	}
	return prs, retry, nil
}

func reviewVerdict(value string) string {
	switch strings.ToUpper(value) {
	case "APPROVED":
		return "approved"
	case "CHANGES_REQUESTED", "CHANGES REQUESTED":
		return "changesRequested"
	case "COMMENTED":
		return "commented"
	case "FAILED":
		return "failed"
	}
	return ""
}

// A fresh request alone is not evidence of disagreement. Look for an
// explicit objection by the author after the current-head review.
var reviewObjection = regexp.MustCompile(`(?im)^\s*(?:i (?:strongly )?(?:disagree|dispute|object)\b|(?:this|that|it) (?:is|looks like) a false positive\b)`)

func (pr remoteReviewPR) disputedAfter(posted int64) int64 {
	var at int64
	check := func(d reviewDiscussion) {
		for _, c := range d.Nodes {
			when := reviewStamp(c.CreatedAt)
			if when > posted && c.Author.Login != "" && strings.EqualFold(c.Author.Login, pr.Author.Login) && reviewObjection.MatchString(c.BodyText) {
				at = max(at, when)
			}
		}
	}
	check(pr.Comments)
	for _, t := range pr.ReviewThreads.Nodes {
		if !t.IsResolved {
			check(t.Comments)
		}
	}
	return at
}

func (v *reviewService) makeRow(pr remoteReviewPR, files *reviewFiles, active map[string]activeReview, now time.Time) (reviewRow, bool) {
	ref := pr.ref()
	r := files.record(ref)
	h := pr.HeadRefOid
	row := reviewRow{
		ID: strings.Replace(ref, "#", "-", 1), Repo: pr.Repository.Name, Number: pr.Number,
		URL:   fmt.Sprintf("https://github.com/%s/%s/pull/%d", v.cfg.Org, pr.Repository.Name, pr.Number),
		Title: reviewString(pr.Title), Author: reviewString(pr.Author.Login), Head: &h,
		PRState: strings.ToLower(pr.State), Draft: pr.IsDraft, Actions: []string{}, base: pr.BaseRefName, ref: ref, rank: r.rank,
	}
	// GitHub does not guarantee a push timestamp. Authored, committed
	// and updated times cannot substitute for it.
	if pr.HeadRef.Target.OID == h {
		row.HeadPushedAt = reviewSince(reviewStamp(pr.HeadRef.Target.PushedDate))
	}
	if r.round > 0 {
		row.Round = &r.round
	}
	if r.rank == 0 {
		row.rank = 1 << 20
	}
	receipt := r.receipt
	t := r.timing
	currentRun := t.Head == h
	if currentRun {
		row.ThreadID = reviewString(r.threadID)
	}
	var posted int64
	var verdict, body string
	if receipt.Head == h {
		posted = reviewStamp(receipt.Date)
		verdict = reviewVerdict(receipt.ReviewState)
		body = receipt.Finding
	}
	if currentRun && (t.Status == "POSTED" || posted > 0) {
		text, findings := v.artifacts(ref, t.Run, h)
		row.Findings = findings
		if body == "" {
			body = text
		}
	}
	for _, entry := range pr.Reviews.Nodes {
		if !strings.EqualFold(entry.Author.Login, v.cfg.Login) || entry.Commit.OID != h || reviewVerdict(entry.State) == "" {
			continue
		}
		at := reviewStamp(entry.SubmittedAt)
		if at == 0 || at+60000 < posted {
			continue
		}
		posted = max(at, posted)
		verdict = reviewVerdict(entry.State)
		if body == "" || receipt.Head != h || at > reviewStamp(receipt.Date) {
			body = entry.BodyText
		}
		if len(entry.Comments.Nodes) > 0 || row.Findings == nil {
			row.Findings = extractFindings(entry.Comments.Nodes)
		}
	}
	row.Sentence = reviewSentence(body)
	row.Verdict = reviewString(verdict)
	requested := pr.requested(v.cfg.Login)
	requestTime := pr.requestTime(v.cfg.Login)
	for _, event := range pr.TimelineItems.Nodes {
		if requestTime != 0 && reviewStamp(event.CreatedAt) == requestTime && strings.EqualFold(event.RequestedReviewer.Login, v.cfg.Login) {
			row.RequestedBy = reviewString(event.Actor.Login)
		}
	}
	if r.commentHead == h && r.commentAt > posted {
		requested = true
		if r.commentAt > requestTime {
			row.RequestedBy = row.Author
		}
		requestTime = max(r.commentAt, requestTime)
	}
	freshRequest := requested && (posted == 0 && r.reviewed != h || requestTime > posted)
	job, running := active[r.threadID]
	if !running && t.Finished == 0 && r.used == nil {
		job, running = active[ref]
	}
	failed := currentRun && t.Status == "FAILED" && t.Finished*1000 > posted
	today := reviewToday(posted, now)
	own := strings.EqualFold(pr.Author.Login, v.cfg.Login)
	paused := r.paused
	dispute := int64(0)
	if verdict == "changesRequested" && posted != 0 {
		dispute = pr.disputedAfter(posted)
	}
	if currentRun && t.Finished > 0 && posted == 0 && t.Status == "POSTED" {
		posted = t.Finished * 1000
		today = reviewToday(posted, now)
	}

	var plan reviewPlan
	if files.control != nil {
		plan = files.control.PRs[ref]
	}
	manual := (plan.Added || plan.Start || plan.Hold) && !pr.IsDraft
	switch {
	case pr.State != "OPEN":
		// Local flags and even a late T3 completion cannot reopen a closed PR.
		if !today && !reviewToday(reviewStamp(pr.ClosedAt), now) {
			return reviewRow{}, false
		}
		row.State = "done"
		row.Since = reviewSince(max(posted, reviewStamp(pr.ClosedAt)))
		return row, true
	case running:
		row.State = "reviewing"
		row.ThreadID = reviewString(job.id)
		row.Since = reviewSince(job.since)
		n := r.round + 1
		row.Round = &n
		return row, true
	case manual && !r.skipped && (!paused || plan.Start || plan.Hold):
		row.State = "waiting"
		row.Since = reviewSince(requestTime)
		row.Priority = files.priority == ref
		if row.Priority {
			row.rank = -1
		}
		row.Reason = reviewString("Waiting for a free review slot.")
		if r.dependency != "" {
			row.Reason = reviewString("Waiting for " + r.dependency + ".")
		}
		row.Actions = append(row.Actions, "skip")
		if !paused {
			row.Actions = append(row.Actions, "next", "order")
		}
	case currentRun && t.Status == "RECHECKED" && reviewToday(t.Finished*1000, now):
		row.State = "done"
		row.Since = reviewSince(t.Finished * 1000)
		if r.used != nil {
			row.Sentence = reviewString(r.used.Summary)
		}
	case currentRun && t.Started > 0 && t.Finished == 0 && t.Started*1000 > posted && now.Sub(time.Unix(t.Started, 0)) < 24*time.Hour:
		row.State = "needsYou"
		row.Reason = reviewString("stopped")
		row.Since = reviewSince(t.Started * 1000)
		row.Sentence = reviewString("No live review or completed result was found for this run.")
	case r.skipped:
		row.State = "skipped"
		row.Since = reviewSince(r.skippedAt)
		row.Actions = append(row.Actions, "resume")
		return row, true
	case paused:
		row.State = "needsYou"
		row.Reason = reviewString("decide")
		row.Since = reviewSince(r.pausedAt)
		row.Sentence = reviewString("The reviewer reached its round limit and needs your decision.")
		row.Actions = append(row.Actions, "skip")
	case dispute > 0:
		row.State = "needsYou"
		row.Reason = reviewString("decide")
		row.Since = reviewSince(dispute)
		row.Sentence = reviewString("The author disputes the latest change request.")
	case failed:
		row.State = "needsYou"
		row.Reason = reviewString("reviewerFailed")
		row.Since = reviewSince(t.Finished * 1000)
		row.Sentence = reviewString("The reviewer stopped before it could finish this version.")
		row.Verdict = reviewString("failed")
	case verdict == "changesRequested" && today && requestTime <= posted:
		row.State = "done"
		row.Since = reviewSince(posted)
	case freshRequest && !pr.IsDraft:
		row.State = "waiting"
		row.Since = reviewSince(requestTime)
		row.Priority = files.priority == ref
		if row.Priority {
			row.rank = -1
		}
		reason := "Waiting for the reviewer to start."
		if files.busy {
			reason = "Waiting for a free review slot."
		}
		if r.dependency != "" {
			reason = "Waiting for " + r.dependency + "."
		}
		row.Reason = &reason
		row.Actions = append(row.Actions, "skip", "next", "order")
	case (verdict == "commented" || verdict == "") && receipt.Head == h && strings.HasPrefix(strings.ToLower(receipt.Verdict), "lgtm") && !own && !pr.IsDraft:
		row.State = "needsYou"
		row.Reason = reviewString("approve")
		row.Since = reviewSince(posted)
		row.Sentence = reviewString("The reviewer found no blockers. Check this version before approving.")
	case today:
		row.State = "done"
		row.Since = reviewSince(posted)
	default:
		return reviewRow{}, false
	}
	if row.Author != nil && !own && !pr.IsDraft && verdict != "approved" {
		row.Actions = append(row.Actions, "approve")
	}
	return row, true
}
