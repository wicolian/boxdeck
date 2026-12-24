package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func cleanupFixture(t *testing.T) *app {
	t.Helper()
	a := testApp(t)
	h := &a.cleanup.host
	h.proc = t.TempDir()
	h.roots = nil
	h.exec = func(_ context.Context, dir, bin string, args ...string) (string, error) {
		if bin == "ps" {
			return "worker", nil
		}
		if bin == "docker" && args[2] == "system" {
			return "{}", nil
		}
		t.Fatalf("unexpected command %s %v", bin, args)
		return "", errors.New("refused")
	}
	h.space = func(string) (*int64, *int64) { return observed(int64(7)), observed(int64(100)) }
	return a
}

func cleanupRequest(a *app, method, path, body string, owner bool, credential string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/mind/cleanup/"+path, strings.NewReader(body))
	if owner {
		r.AddCookie(&http.Cookie{Name: "boxdeck", Value: a.cookieValue(time.Unix(time.Now().Unix()/3600*3600+7200, 0))})
	}
	if credential == "tv" {
		r.AddCookie(&http.Cookie{Name: "boxdeck_tv", Value: "screen"})
	} else if credential != "" {
		r.Header.Set("Authorization", "Bearer "+credential)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestCleanupRequiresOwnerCookieAndRejectsCommands(t *testing.T) {
	a := cleanupFixture(t)
	a.cfg.Tokens = []string{"agent"}
	a.cfg.ReadOnlyTokens = []string{"bdr_fixture"}
	a.tv.data = tvSettings{Devices: []tvDevice{{ID: a.sign("tv:screen")}}}
	for _, path := range []string{"preview", "history", "auto", "run"} {
		for _, id := range []string{"", "agent", "bdr_fixture", "tv", "shortcut"} {
			if w := cleanupRequest(a, "GET", path, "", false, id); w.Code != 403 {
				t.Fatalf("allowed %s to %s", id, path)
			}
			if id != "" && cleanupRequest(a, "GET", path, "", true, id).Code != 403 {
				t.Fatal("mixed credentials allowed")
			}
		}
	}
	if w := request(a, "GET", "/api/mind/cleanup/preview", true); w.Code != 403 {
		t.Fatal("basic auth allowed")
	}
	for _, body := range []string{`{"path":"folder"}`, `{"command":"ls"}`} {
		if w := cleanupRequest(a, "POST", "run", body, true, ""); w.Code != 400 {
			t.Fatal("accepted arbitrary target")
		}
	}
	if w := cleanupRequest(a, "GET", "auto", "", true, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal("auto must default off")
	}
}

func TestCleanupSkipsChangedFilesAndEscapedLinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux mount guard")
	}
	a := cleanupFixture(t)
	dir := filepath.Join(a.cfg.home, ".cache", "go-build")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(dir, "item")
	if e := os.WriteFile(file, []byte("one"), 0600); e != nil {
		t.Fatal(e)
	}
	old := time.Now().Add(-48 * time.Hour)
	if e := os.Chtimes(file, old, old); e != nil {
		t.Fatal(e)
	}
	var p cleanupPreview
	w := cleanupRequest(a, "GET", "preview", "", true, "")
	if json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p.Items) != 1 || !p.Items[0].Eligible {
		t.Fatalf("preview %s", w.Body.String())
	}
	payload := fmt.Sprintf(`{"previewId":%q,"itemIds":[%q]}`, p.ID, p.Items[0].ID)
	if e := os.WriteFile(file, []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	w = cleanupRequest(a, "POST", "run", payload, true, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"skipped"`) {
		t.Fatalf("changed item: %s", w.Body.String())
	}
	if cleanupRequest(a, "POST", "run", payload, true, "").Code != 409 {
		t.Fatal("replayed preview")
	}
	if e := os.Rename(dir, dir+".old"); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(t.TempDir(), dir); e != nil {
		t.Fatal(e)
	}
	if a.cleanup.host.cache(t.Context(), "go", "").Eligible {
		t.Fatal("escaped cache eligible")
	}
	if i := a.cleanup.host.cache(t.Context(), "manual", "agent-browser-profiles"); i.Eligible {
		t.Fatal("browser profile offered")
	}
}

func TestCleanupAutoDryRunRecoveryAndCooldown(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux mount guard")
	}
	a := cleanupFixture(t)
	h := &a.cleanup.host
	for _, path := range []string{".cache/go-build", ".npm/_cacache"} {
		if e := os.MkdirAll(filepath.Join(h.home, path), 0700); e != nil {
			t.Fatal(e)
		}
	}
	free := int64(7)
	h.space = func(string) (*int64, *int64) { return observed(free), observed(int64(100)) }
	calls := 0
	original := h.exec
	h.exec = func(ctx context.Context, dir, bin string, args ...string) (string, error) {
		if bin == "go" && strings.Join(args, " ") == "clean -cache" {
			calls++
			free = 16
			return "", nil
		}
		return original(ctx, dir, bin, args...)
	}
	a.checkCleanup()
	if calls != 0 || len(a.cleanup.state.Runs) != 1 || !a.cleanup.state.Runs[0].Dry || a.cleanup.state.Runs[0].Items[0].Status != "wouldRemove" {
		t.Fatal("disabled auto did not dry run")
	}
	if w := cleanupRequest(a, "PUT", "auto", `{"enabled":true}`, true, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	a.checkCleanup()
	if calls != 0 {
		t.Fatal("hourly limit bypassed")
	}
	a.cleanup.state.LastAuto = time.Now().Add(-2 * time.Hour).UnixMilli()
	a.checkCleanup()
	history := newCleanup(a).state
	if calls != 1 || !history.Enabled || len(history.Runs) != 2 || *history.Runs[0].Freed != 9 || history.Runs[0].Items[1].Status != "skipped" {
		t.Fatal("did not stop at recovery, persist or measure actual free space")
	}
}

func TestCleanupDockerUseAndManualConfirmation(t *testing.T) {
	a := cleanupFixture(t)
	active := true
	removed := false
	imgID := "sha256:" + strings.Repeat("a", 64)
	a.cleanup.host.exec = func(_ context.Context, dir, bin string, args ...string) (string, error) {
		if bin == "ps" {
			return "worker", nil
		}
		if bin != "docker" {
			t.Fatalf("unexpected command %s", bin)
		}
		switch args[2] {
		case "system":
			return fmt.Sprintf(`{"BuildCache":[{"ID":"sample","InUse":"false","Size":"4MB"}],"Images":[{"ID":"%s","Containers":"0","Tag":"v1","Repository":"studio","Size":"unknown"}],"Volumes":[{"Name":"active","Links":"1","Driver":"local"}]}`, imgID), nil
		case "buildx":
			if active {
				return "Running", nil
			}
			return "Completed", nil
		case "image":
			if args[3] == "ls" {
				return "", nil
			}
			if strings.Join(args[3:], " ") == "rm --no-prune "+imgID {
				removed = true
				return "", nil
			}
		}
		t.Fatalf("unexpected operation %v", args)
		return "", nil
	}
	var p cleanupPreview
	w := cleanupRequest(a, "GET", "preview", "", true, "")
	if json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p.Items) != 2 || p.Items[0].Eligible || p.Items[1].Tier != 3 || p.Items[1].Bytes != nil {
		t.Fatalf("unsafe preview %s", w.Body.String())
	}
	payload := fmt.Sprintf(`{"previewId":%q,"itemIds":[%q]}`, p.ID, p.Items[1].ID)
	if cleanupRequest(a, "POST", "run", payload, true, "").Code != 400 || removed {
		t.Fatal("missing manual confirmation")
	}
	payload = strings.TrimSuffix(payload, "}") + fmt.Sprintf(`,"confirmId":%q}`, p.Items[1].ID)
	if cleanupRequest(a, "POST", "run", payload, true, "").Code != 200 || !removed {
		t.Fatal("confirmed item refused")
	}
	active = false
	build := a.cleanup.host.docker(t.Context())[0]
	if !build.Eligible {
		t.Fatal("idle build cache unavailable")
	}
	active = true
	if status, _ := a.cleanup.host.apply(t.Context(), build); status != "skipped" {
		t.Fatal("pruned during active build")
	}
}

func TestCleanupMergedCheckoutRequiresCleanPushedHead(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process guard")
	}
	a := cleanupFixture(t)
	h := &a.cleanup.host
	root := filepath.Join(h.home, "repos")
	repo := filepath.Join(root, "main")
	tree := filepath.Join(root, "child")
	h.roots = []string{root}
	if e := os.MkdirAll(repo, 0700); e != nil {
		t.Fatal(e)
	}
	db, e := sql.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec("CREATE TABLE orchestration_v2_projection_threads(deleted_at,archived_at,payload_json)"); e != nil {
		t.Fatal(e)
	}
	h.mind = &mindService{db: db}
	git := func(dir string, args ...string) string {
		t.Helper()
		v, e := cleanupCommand(t.Context(), dir, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Example", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if e != nil {
			t.Fatalf("git %v: %v", args, e)
		}
		return v
	}
	git(repo, "init", "-b", "main")
	git(repo, "remote", "add", "origin", "https://github.com/example/studio.git")
	git(repo, "commit", "--allow-empty", "-m", "base")
	git(repo, "worktree", "add", "-b", "feature", tree)
	head := git(tree, "rev-parse", "HEAD")
	h.exec = func(ctx context.Context, dir, bin string, args ...string) (string, error) {
		switch bin {
		case "gh":
			return fmt.Sprintf(`[{"state":"MERGED","headRefOid":%q}]`, head), nil
		case "ps":
			return "77 0", nil
		case "git":
			return cleanupCommand(ctx, dir, bin, args...)
		}
		return "", errors.New("unexpected command")
	}
	old := time.Now().Add(-48 * time.Hour)
	if e := os.Chtimes(filepath.Join(tree, ".git"), old, old); e != nil {
		t.Fatal(e)
	}
	original := h.tree(t.Context(), tree)
	if !original.Eligible {
		t.Fatalf("clean checkout rejected: %s", original.Reason)
	}
	dirty := filepath.Join(tree, "new")
	if e := os.WriteFile(dirty, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if status, _ := h.apply(t.Context(), original); status != "skipped" {
		t.Fatal("dirty checkout removed")
	}
	git(tree, "add", "new")
	git(tree, "commit", "-m", "local change")
	if status, _ := h.apply(t.Context(), original); status != "skipped" {
		t.Fatal("unpushed commit removed")
	}
	if b, e := os.ReadFile(dirty); e != nil || string(b) != "keep" {
		t.Fatal("lost work")
	}
}

func TestCleanupOrphanRejectsReusedPID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux procfs identity")
	}
	a := cleanupFixture(t)
	h := &a.cleanup.host
	db, e := sql.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec("CREATE TABLE orchestration_v2_projection_runs(thread_id,run_id,status,completed_at); INSERT INTO orchestration_v2_projection_runs VALUES('t','r','completed','2020-01-01T00:00:00Z')"); e != nil {
		t.Fatal(e)
	}
	h.mind = &mindService{db: db}
	dir := filepath.Join(h.proc, "99999")
	cwd := filepath.Join(h.home, "project")
	for _, v := range []string{dir, cwd} {
		if e := os.MkdirAll(v, 0700); e != nil {
			t.Fatal(e)
		}
	}
	for link, target := range map[string]string{"exe": "/bin/chromium", "cwd": cwd} {
		if e := os.Symlink(target, filepath.Join(dir, link)); e != nil {
			t.Fatal(e)
		}
	}
	put := func(path, text string) {
		if e := os.WriteFile(filepath.Join(h.proc, path), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("uptime", "40000 1")
	put("99999/cmdline", "chromium\x00--headless\x00")
	put("99999/environ", "T3CODE_THREAD_ID=t\x00T3CODE_RUN_ID=r\x00")
	stat := "99999 (chromium) S 1 0 0 0 0 0 0 0 0 0 100 0 0 0 0 0 1 0 1000 999999 256"
	put("99999/stat", stat)
	p := h.orphan(t.Context(), "99999")
	if !p.Eligible || p.Tier != 2 {
		t.Fatal("expected old orphan")
	}
	put("99999/stat", strings.Replace(stat, "1000 ", "2000 ", 1))
	if status, reason := h.apply(t.Context(), p); status != "skipped" || !strings.Contains(reason, "changed") {
		t.Fatal("reused PID reached signal step")
	}
}

func TestCleanupRefusesNestedProfileAndConcurrentRun(t *testing.T) {
	a := cleanupFixture(t)
	dir := filepath.Join(a.cfg.home, ".cache", "artifacts", "user-profile")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	i := a.cleanup.host.cache(t.Context(), "manual", "artifacts")
	if i.Eligible || i.Reason == "" {
		t.Fatal("manual approval could destroy a nested profile")
	}
	a.cleanup.busy.Lock()
	defer a.cleanup.busy.Unlock()
	if w := cleanupRequest(a, "POST", "run", "{}", true, ""); w.Code != 409 {
		t.Fatalf("concurrent request returned %d", w.Code)
	}
}
