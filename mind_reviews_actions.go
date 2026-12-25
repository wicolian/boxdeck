package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type reviewCommand struct {
	Head      string            `json:"head"`
	Confirm   bool              `json:"confirm"`
	Note      string            `json:"note"`
	Settings  *reviewerSettings `json:"settings"`
	Automatic *bool             `json:"automatic"`
	Clear     bool              `json:"clear"`
	Repo      string            `json:"repo"`
	URL       string            `json:"url"`
	ThreadID  string            `json:"threadId"`
	RunID     string            `json:"runId"`
	IDs       []string          `json:"ids"`
}

func (a *app) reviewAction(w http.ResponseWriter, r *http.Request, path string) {
	var body reviewCommand
	invalid := func() { jsonReply(w, 400, object{"error": "Check the review, action and message."}) }
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		invalid()
		return
	}
	id, action, _ := strings.Cut(path, "/")
	ids := []string{id}
	switch {
	case path == "settings" || path == "automatic" || path == "add":
		action = path
		ids = nil
	case slices.Contains([]string{"start", "hold", "release", "edit", "message", "stop", "restart"}, action):
	case path == "order":
		action = "order"
		ids = body.IDs
		if len(ids) < 1 || len(ids) > 35 {
			invalid()
			return
		}
	case action == "approve":
		body.Note = strings.TrimSpace(body.Note)
		if !body.Confirm || !reviewHead.MatchString(body.Head) || body.Note == "" || utf8.RuneCountInString(body.Note) > 1500 {
			invalid()
			return
		}
	case action == "skip" || action == "resume" || action == "next":
	default:
		jsonReply(w, 404, object{"error": "Unknown review action."})
		return
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !reviewLeaf.MatchString(id) || seen[id] {
			invalid()
			return
		}
		seen[id] = true
	}
	service := a.reviews
	service.mu.Lock()
	defer service.mu.Unlock()
	fresh := a.readReviews(r.Context(), true)
	if fresh.Stale || fresh.Checked == nil {
		jsonReply(w, 503, object{"error": "Cannot verify GitHub. Refresh the queue before continuing."})
		return
	}
	current := map[string]reviewRow{}
	for _, row := range fresh.Reviews {
		current[row.ID] = row
	}
	refs := make([]string, 0, len(ids))
	for _, id := range ids {
		row, ok := current[id]
		if !ok || !slices.Contains(row.Actions, action) || row.PRState != "open" || action == "approve" && (row.Head == nil || *row.Head != body.Head) {
			jsonReply(w, 409, object{"error": "The review changed. Refresh and check the current version."})
			return
		}
		refs = append(refs, row.ref)
	}
	service.next = time.Time{}
	if !slices.Contains([]string{"approve", "order", "next", "resume", "skip"}, action) {
		row := current[id]
		if fresh.Automatic == nil {
			jsonReply(w, 409, object{"error": "Connect the queue controls first."})
			return
		}
		if action == "add" {
			if time.Now().Before(service.limitedUntil) {
				jsonReply(w, 503, object{"error": "Wait for GitHub to reconnect."})
				return
			}
			row.ref = service.verifyLink(r.Context(), body.URL)
			if row.ref == "" {
				jsonReply(w, 400, object{"error": "Paste an open, ready PR from your organization."})
				return
			}
			if x, ok := current[strings.Replace(row.ref, "#", "-", 1)]; ok {
				jsonReply(w, 409, object{"error": "This PR is already listed. Open it to manage the review.", "id": x.ID})
				return
			}
		}
		if err := service.controlAction(r.Context(), action, row, body); err != nil {
			jsonReply(w, 409, object{"error": err.Error()})
			return
		}
		jsonReply(w, 200, object{"ok": true})
		return
	}
	if action == "approve" {
		row := current[id]
		verified, stored := service.approve(r.Context(), row, body)
		if !verified {
			jsonReply(w, 503, object{"error": "Approval could not be verified. Check GitHub before retrying."})
			return
		}
		if !stored {
			jsonReply(w, 200, object{"ok": true, "warning": "GitHub approved this version. The local receipt could not be saved."})
			return
		}
		jsonReply(w, 200, object{"ok": true})
		return
	}
	if err := service.queue(action, refs); err != nil {
		jsonReply(w, 409, object{"error": "The queue changed or is busy. Refresh before trying again."})
		return
	}
	jsonReply(w, 200, object{"ok": true})
}

// The preceding uncached query verified the viewer, open state, draft,
// author, eligibility and current head. Pin the write and check the receipt.
func (v *reviewService) approve(ctx context.Context, row reviewRow, cmd reviewCommand) (verified, stored bool) {
	b, _ := json.Marshal(object{"event": "APPROVE", "body": cmd.Note, "commit_id": cmd.Head})
	endpoint := fmt.Sprintf("repos/%s/%s/pulls/%d/reviews", v.cfg.Org, row.Repo, row.Number)
	response, err := v.run(ctx, endpoint, b)
	var result struct {
		State     string
		User      reviewUser
		Head      string `json:"commit_id"`
		URL       string `json:"html_url"`
		Submitted string `json:"submitted_at"`
	}
	if err != nil || json.Unmarshal(response, &result) != nil || result.State != "APPROVED" || result.Head != cmd.Head || !strings.EqualFold(result.User.Login, v.cfg.Login) {
		return false, false
	}
	record := reviewReceipt{Mode: "desk", Head: cmd.Head, Date: result.Submitted, ReviewState: result.State, Verdict: "lgtm", URL: result.URL, Finding: cmd.Note}
	return true, v.recordApproval(row, record) == nil
}

func lockReview(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func (v *reviewService) recordApproval(row reviewRow, record reviewReceipt) error {
	if !strings.HasPrefix(record.URL, row.URL+"#pullrequestreview-") || reviewStamp(record.Date) == 0 {
		return errReviewUnavailable
	}
	lane := "main"
	if row.base == "legacy" || row.base == "prod" {
		lane = "legacy"
	}
	root, err := os.OpenRoot(v.cfg.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := lane + "/receipts"
	if err = root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := lockReview(root, dir+"/"+row.ID+".jsonl")
	if err != nil {
		return err
	}
	defer f.Close()
	var old []byte
	if old, err = io.ReadAll(io.LimitReader(f, 2<<20)); err != nil || len(old) >= 2<<20 {
		return errReviewUnavailable
	}
	for line := range strings.SplitSeq(string(old), "\n") {
		var item reviewReceipt
		if json.Unmarshal([]byte(line), &item) == nil && item.URL == record.URL {
			return nil
		}
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		if _, err = f.WriteString("\n"); err != nil {
			return err
		}
	}
	return json.NewEncoder(f).Encode(record)
}

func reviewReplace(root *os.Root, name, text string) error {
	tmp := ".queue-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.WriteString(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}
func reviewTouch(root *os.Root, name string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}
func reviewRemove(root *os.Root, name string) error {
	err := root.Remove(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (v *reviewService) queue(action string, refs []string) error {
	state, err := os.OpenRoot(v.cfg.State)
	if err != nil {
		return err
	}
	defer state.Close()
	root, err := os.OpenRoot(v.cfg.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	// Serialize selection with the watcher's admission lock, then use its
	// queue-order lock for the atomic replacement.
	admission, err := lockReview(root, ".admission.lock")
	if err != nil {
		return err
	}
	defer admission.Close()
	for _, ref := range refs {
		leaf := strings.Replace(ref, "#", "-", 1)
		repo, _, _ := strings.Cut(ref, "#")
		claim, err := lockReview(state, "pr-claim-"+leaf)
		if err != nil {
			return err
		}
		defer claim.Close()
		if reviewFileTime(state, "skipped-repos/"+repo) > 0 || action != "resume" && reviewFileTime(state, "skipped/"+ref) > 0 ||
			(action == "order" || action == "next") && reviewFileTime(root, ".paused/"+leaf) > 0 {
			return errReviewUnavailable
		}
	}
	switch action {
	case "skip":
		if err = state.MkdirAll("skipped", 0700); err != nil {
			return err
		}
		return reviewTouch(state, "skipped/"+refs[0])
	case "resume":
		if err = reviewRemove(state, "skipped/"+refs[0]); err != nil {
			return err
		}
	case "next":
		if err = reviewReplace(state, "priority-review", refs[0]+"\n"); err != nil {
			return err
		}
		if err = reviewTouch(state, "dispatch-wake"); err != nil {
			return err
		}
	case "order":
		lock, err := lockReview(state, "queue-order.lock")
		if err != nil {
			return err
		}
		defer lock.Close()
		if err = reviewReplace(state, "queue-order", strings.Join(refs, "\n")+"\n"); err != nil {
			return err
		}
		if err = reviewRemove(state, "priority-review"); err != nil {
			return err
		}
	default:
		return errReviewUnavailable
	}
	return reviewTouch(state, "capacity-retry-teammate")
}
