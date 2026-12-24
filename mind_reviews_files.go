package main

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	reviewRef         = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]{0,99})#([1-9][0-9]{0,8})$`)
	reviewLeaf        = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]{0,99})-([1-9][0-9]{0,8})$`)
	reviewThreadTitle = regexp.MustCompile(`^Review ([A-Za-z0-9][A-Za-z0-9_.-]{0,99}) #([1-9][0-9]{0,8})$`)
)

type reviewReceipt struct {
	Date        string `json:"date"`
	Head        string `json:"head"`
	URL         string `json:"url"`
	Mode        string `json:"mode"`
	Verdict     string `json:"verdict"`
	ReviewState string `json:"reviewState"`
	Finding     string `json:"finding,omitempty"`
}
type reviewTiming struct {
	Run, Head, Status string
	Started, Finished int64
}
type reviewRecord struct {
	used                                        *reviewRun
	cancelled                                   bool
	blocked                                     string
	controlled                                  bool
	receipt                                     reviewReceipt
	timing                                      reviewTiming
	round                                       int
	skipped, paused                             bool
	pausedAt, skippedAt                         int64
	commentHead, dependency, reviewed, threadID string
	commentAt                                   int64
	rank                                        int
}
type reviewFiles struct {
	control  *reviewControl
	records  map[string]*reviewRecord
	ignored  map[string]bool
	priority string
	busy     bool
}

func (s *reviewFiles) record(ref string) *reviewRecord {
	if s.records[ref] == nil {
		s.records[ref] = &reviewRecord{}
	}
	return s.records[ref]
}
func refFromLeaf(leaf string) string {
	m := reviewLeaf.FindStringSubmatch(leaf)
	if m == nil {
		return ""
	}
	return m[1] + "#" + m[2]
}
func reviewStamp(raw string) int64 {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		if n < 1e12 {
			return n * 1000
		}
		return n
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}
func reviewToday(stamp int64, now time.Time) bool {
	return stamp > 0 && time.UnixMilli(stamp).In(now.Location()).Format(time.DateOnly) == now.Format(time.DateOnly)
}

// Reads are confined to the configured roots. Never walk worker checkouts
// or load arbitrary paths from timing records or GitHub.
func reviewBytes(root *os.Root, path string) []byte {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return nil
	}
	f, err := root.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 2<<20))
	return b
}
func reviewFileTime(root *os.Root, path string) int64 {
	if f, err := root.Lstat(path); err == nil && f.Mode().IsRegular() {
		return f.ModTime().UnixMilli()
	}
	return 0
}
func scanReviews(cfg reviewConfig, now time.Time) (*reviewFiles, error) {
	root, err := os.OpenRoot(cfg.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	state, err := os.OpenRoot(cfg.State)
	if err != nil {
		return nil, err
	}
	defer state.Close()
	s := &reviewFiles{records: map[string]*reviewRecord{}, ignored: map[string]bool{}}
	s.control = readControl(state)
	if s.control != nil {
		for ref := range s.control.PRs {
			s.record(ref).controlled = true
		}
		waits, _ := fs.Glob(state.FS(), "review-waits/*")
		for _, p := range waits {
			ref := filepath.Base(p)
			if !reviewRef.MatchString(ref) {
				continue
			}
			reason := strings.TrimSpace(string(reviewBytes(state, p)))
			if slices.Contains([]string{missingModel, missingLimits, limitedModel, missingCatalog}, reason) {
				s.record(ref).blocked = reason
			}
		}
	}
	s.priority = strings.TrimSpace(string(reviewBytes(state, "priority-review")))
	s.busy = reviewFileTime(state, "capacity-retry-teammate") != 0
	if reviewRef.MatchString(s.priority) {
		s.record(s.priority)
	}
	skippedRepos, _ := fs.Glob(state.FS(), "skipped-repos/*")
	for _, p := range skippedRepos {
		if reviewFileTime(state, p) > 0 {
			s.ignored[filepath.Base(p)] = true
		}
	}
	skips, _ := fs.Glob(state.FS(), "skipped/*")
	for _, p := range skips {
		ref := filepath.Base(p)
		if at := reviewFileTime(state, p); reviewRef.MatchString(ref) && at > 0 {
			r := s.record(ref)
			r.skipped = true
			r.skippedAt = at
		}
	}
	paused, _ := fs.Glob(root.FS(), ".paused/*")
	for _, p := range paused {
		if ref := refFromLeaf(filepath.Base(p)); ref != "" {
			if at := reviewFileTime(root, p); at > 0 {
				r := s.record(ref)
				r.paused = true
				r.pausedAt = at
			}
		}
	}
	for i, ref := range strings.Fields(string(reviewBytes(state, "queue-order"))) {
		if reviewRef.MatchString(ref) {
			s.record(ref).rank = i + 1
		}
	}
	for line := range strings.SplitSeq(string(reviewBytes(state, "dependency-waits")), "\n") {
		if ref, reason, ok := strings.Cut(line, "\t"); ok && reviewRef.MatchString(ref) {
			s.record(ref).dependency = strings.TrimSpace(reason)
		}
	}
	for line := range strings.SplitSeq(string(reviewBytes(state, "comment-requests")), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 4 || !reviewHead.MatchString(parts[3]) {
			continue
		}
		if ref := parts[0] + "#" + parts[1]; reviewRef.MatchString(ref) {
			r := s.record(ref)
			r.commentHead = parts[3]
			r.commentAt = reviewStamp(parts[2])
		}
	}
	for line := range strings.SplitSeq(string(reviewBytes(state, "reviewed.txt")), "\n") {
		if ref, head, ok := strings.Cut(line, "@"); ok && reviewRef.MatchString(ref) && reviewHead.MatchString(head) {
			s.record(ref).reviewed = head
		}
	}
	for _, lane := range []string{"main", "legacy"} {
		paths, _ := fs.Glob(root.FS(), lane+"/receipts/*.jsonl")
		for _, path := range paths {
			ref := refFromLeaf(strings.TrimSuffix(filepath.Base(path), ".jsonl"))
			if ref == "" {
				continue
			}
			r := s.record(ref)
			for line := range strings.SplitSeq(string(reviewBytes(root, path)), "\n") {
				var entry reviewReceipt
				if json.Unmarshal([]byte(line), &entry) != nil || !reviewHead.MatchString(entry.Head) {
					continue
				}
				r.round++
				if reviewStamp(entry.Date) >= reviewStamp(r.receipt.Date) {
					r.receipt = entry
				}
			}
		}
	}
	timings, _ := fs.Glob(root.FS(), ".slack/*.timing.json")
	for _, p := range timings {
		ref := refFromLeaf(strings.TrimSuffix(filepath.Base(p), ".timing.json"))
		var t reviewTiming
		if ref == "" || json.Unmarshal(reviewBytes(root, p), &t) != nil || !reviewSlug.MatchString(t.Run) {
			continue
		}
		r := s.record(ref)
		r.timing = t
		if t.Finished == 0 || reviewToday(t.Finished*1000, now) || t.Status == "FAILED" {
			r.threadID = reviewThreadID(root, ref, t.Run)
			dir, used := reviewerReceipt(root, ref, t.Run)
			if used != nil {
				r.used = used
				r.threadID = used.ThreadID
				r.cancelled = reviewFileTime(root, dir+"cancelled") != 0
			}
		}
	}
	return s, nil
}

func artifactDir(ref, run, lane string) string {
	return lane + "/runs/" + strings.Replace(ref, "#", "-", 1) + "/" + run + "/artifacts/"
}
func reviewerReceipt(root *os.Root, ref, run string) (string, *reviewRun) {
	for _, lane := range []string{"main", "legacy"} {
		dir := artifactDir(ref, run, lane)
		var used reviewRun
		if json.Unmarshal(reviewBytes(root, dir+"reviewer.json"), &used) == nil && jarvisTargetID.MatchString(used.ThreadID) && used.RunID != "" {
			return dir, &used
		}
	}
	return "", nil
}

func reviewThreadID(root *os.Root, ref, run string) string {
	for _, lane := range []string{"main", "legacy"} {
		paths, _ := fs.Glob(root.FS(), artifactDir(ref, run, lane)+"*.t3.json")
		for _, path := range paths {
			var item struct{ ThreadID string }
			if json.Unmarshal(reviewBytes(root, path), &item) == nil && jarvisTargetID.MatchString(item.ThreadID) {
				return item.ThreadID
			}
		}
	}
	return ""
}

type activeReview struct {
	id    string
	since int64
}

func (a *app) activeReviews() map[string]activeReview {
	live := a.mind.liveData(false)
	result := map[string]activeReview{}
	if live["stale"] == true {
		return result
	}
	for _, row := range live["agents"].([]object) {
		title, _ := row["title"].(string)
		id, _ := row["threadId"].(string)
		since, _ := row["startedAt"].(int64)
		if id == "" {
			continue
		}
		job := activeReview{id, since}
		result[id] = job
		// t3 thread start --wait only fills its JSON file on completion.
		if m := reviewThreadTitle.FindStringSubmatch(title); m != nil {
			result[m[1]+"#"+m[2]] = job
		}
	}
	return result
}

func (r *reviewRecord) candidate(now time.Time) bool {
	if r.controlled || r.paused || r.skipped || r.commentHead != "" || r.rank > 0 || r.dependency != "" {
		return true
	}
	if reviewToday(reviewStamp(r.receipt.Date), now) || reviewToday(r.timing.Finished*1000, now) || r.receipt.ReviewState == "CHANGES_REQUESTED" || r.receipt.ReviewState == "COMMENTED" && strings.HasPrefix(strings.ToLower(r.receipt.Verdict), "lgtm") {
		return true
	}
	t := r.timing
	return t.Status == "FAILED" || t.Started > 0 && t.Finished == 0 && now.Sub(time.Unix(t.Started, 0)) < 24*time.Hour
}

type reviewComment struct{ Path, Body, BodyText string }
type reviewPost struct {
	Commit      string `json:"commit_id"`
	State, Body string
	Comments    []reviewComment
}

func (v *reviewService) artifacts(ref, run, head string) (string, []reviewFinding) {
	if !reviewSlug.MatchString(run) {
		return "", nil
	}
	root, err := os.OpenRoot(v.cfg.Root)
	if err != nil {
		return "", nil
	}
	defer root.Close()
	var body string
	var findings []reviewFinding
	for _, lane := range []string{"main", "legacy"} {
		dir := artifactDir(ref, run, lane)
		for _, file := range []string{"post-response.json", "review-payload.json"} {
			var p reviewPost
			if json.Unmarshal(reviewBytes(root, dir+file), &p) != nil || p.Commit != head {
				continue
			}
			if body == "" {
				body = p.Body
			}
			if p.Comments != nil {
				findings = extractFindings(p.Comments)
			}
		}
	}
	return body, findings
}

var findingLevel = regexp.MustCompile(`(?i)\b(P[0-3]|critical|high|medium|low|nit)\b`)

func extractFindings(comments []reviewComment) []reviewFinding {
	if comments == nil {
		return nil
	}
	items := []reviewFinding{}
	rank := map[string]int{"P0": 0, "CRITICAL": 0, "P1": 1, "HIGH": 1, "P2": 2, "MEDIUM": 2, "P3": 3, "LOW": 3, "NIT": 4}
	for _, comment := range comments {
		text := strings.TrimSpace(comment.BodyText)
		if text == "" {
			text = strings.TrimSpace(comment.Body)
		}
		if text == "" {
			continue
		}
		first, _, _ := strings.Cut(text, "\n")
		level := strings.ToUpper(findingLevel.FindString(first[:min(len(first), 48)]))
		items = append(items, reviewFinding{len(items) + 1, reviewString(level), reviewString(comment.Path), text})
	}
	score := func(item reviewFinding) int {
		if item.Severity == nil {
			return 5
		}
		return rank[*item.Severity]
	}
	slices.SortStableFunc(items, func(x, y reviewFinding) int { return score(x) - score(y) })
	return items
}
func reviewSentence(body string) *string {
	scan := bufio.NewScanner(strings.NewReader(body))
	for scan.Scan() {
		text := strings.TrimSpace(strings.Trim(scan.Text(), " #*_\t"))
		if text == "" || strings.HasPrefix(text, "<!--") || strings.HasPrefix(text, "Last reviewed commit:") {
			continue
		}
		text = strings.ReplaceAll(text, "**", "")
		if line, _, found := strings.Cut(text, ". "); found {
			text = line + "."
		}
		if len([]rune(text)) > 240 {
			text = string([]rune(text)[:237]) + "..."
		}
		return reviewString(text)
	}
	return nil
}
