package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCleanupOldBuildsButtonRechecksEveryTag(t *testing.T) {
	a := cleanupFixture(t)
	h := &a.cleanup.host
	now := time.Now()
	tags := []string{"one", "two", "three", "four", "five", "latest", "ancestor", "stopped", "pulled", "fresh", "moving", "extra"}
	ids := map[string]string{}
	rows := []object{}
	for i, tag := range tags {
		ids[tag] = fmt.Sprintf("sha256:%064x", i+1)
		rows = append(rows, object{"Repository": "studio", "Tag": tag, "ID": ids[tag], "Containers": "0", "Size": "5MB"})
	}
	// Keep the three youngest builds, even if they are days old.
	snapshot, _ := json.Marshal(object{"Images": rows})
	var removed []string
	changed := false
	h.space = func(string) (*int64, *int64) { return observed(int64(2)), observed(int64(100)) }
	h.exec = func(ctx context.Context, dir, bin string, args ...string) (string, error) {
		if bin != "docker" || len(args) < 4 {
			t.Fatalf("unexpected command %v", args)
		}
		op := strings.Join(args[2:4], " ")
		switch op {
		case "system df":
			return string(snapshot), nil
		case "image ls":
			return "", nil
		case "image inspect":
			var lines []string
			for i, tag := range tags {
				id := ids[tag]
				if changed && tag == "moving" {
					id = "sha256:" + strings.Repeat("d", 64)
				}
				days := i + 4
				if tag == "fresh" {
					days = 1
				}
				aliases := "1 studio:" + tag
				if tag == "pulled" {
					aliases = "2 studio:pulled other:latest"
				}
				lines = append(lines, fmt.Sprintf("%s %s %s", id, now.Add(-time.Duration(days)*24*time.Hour).Format(time.RFC3339Nano), aliases))
			}
			return strings.Join(lines, "\n"), nil
		case "container ls":
			filter := args[len(args)-1]
			if filter == "ancestor="+ids["ancestor"] || filter == "ancestor="+ids["stopped"] || changed && filter == "ancestor="+ids["four"] {
				return "container", nil
			}
			if !strings.Contains(strings.Join(args, " "), "--all") {
				t.Error("stopped containers ignored")
			}
			return "", nil
		case "image rm":
			if len(args) != 6 || args[4] != "--no-prune" || !strings.HasPrefix(args[5], "studio:") {
				t.Fatalf("unsafe remove %v", args)
			}
			removed = append(removed, args[5])
			return "", nil
		}
		t.Fatalf("unexpected operation %v", args)
		return "", nil
	}
	w := cleanupRequest(a, "GET", "preview", "", true, "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	p := a.cleanup.previews[0]
	var group cleanupItem
	for _, i := range p.Items {
		if i.Name == "Old builds of studio" {
			group = i
		}
	}
	if !group.ButtonOnly || !group.Eligible || group.Tier != 2 || len(group.Members) != 5 {
		t.Fatalf("wrong group %+v", group)
	}
	run, ok := a.runCleanup([]cleanupItem{group}, "auto", false)
	if !ok || len(removed) != 0 || len(run.Items) != 1 || run.Items[0].Status != "skipped" {
		t.Fatal("automatic mode must not touch local builds")
	}
	changed = true
	body := fmt.Sprintf(`{"previewId":%q,"itemIds":[%q]}`, p.ID, group.ID)
	w = cleanupRequest(a, "POST", "run", body, true, "")
	if w.Code != 200 || len(removed) != 3 {
		t.Fatalf("unexpected removal set %v status %d", removed, w.Code)
	}
	for _, tag := range removed {
		if tag != "studio:extra" && tag != "studio:five" && tag != "studio:three" {
			t.Errorf("unsafe removal %s", tag)
		}
	}
}

func TestCleanupBuildRetentionUsesDistinctNewerImagesForEveryAlias(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		age     int
		aliases []string
		allow   bool
	}{
		{"both tags old", 100, []string{"studio:old", "studio:also-old"}, true},
		{"young fourth", 70, []string{"studio:old"}, false},
		{"one latest", 100, []string{"studio:old", "studio:latest"}, false},
		{"other repo lacks builds", 100, []string{"studio:old", "studio-extra:old"}, false},
		{"all repos retain enough", 100, []string{"studio:old", "client:old"}, true},
		{"protected repo", 100, []string{"config:old"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := map[string]taggedBuild{}
			for _, repo := range []string{"studio", "client", "config", "studio-extra"} {
				for i, tag := range []string{"new", "newer", "newest"} {
					id := fmt.Sprint(i)
					if repo == "studio-extra" {
						id = "same"
					}
					key := repo + ":" + tag
					builds[key] = taggedBuild{id, now.Add(-time.Duration(i+1) * time.Hour), []string{key}}
				}
			}
			b := taggedBuild{"old", now.Add(-time.Duration(tc.age) * time.Hour), tc.aliases}
			for _, tag := range tc.aliases {
				builds[tag] = b
			}
			if (len(b.guards(builds, retainedTags(builds))) > 0) != tc.allow {
				t.Fatalf("unexpected retention decision for %v", tc.aliases)
			}
		})
	}
}
