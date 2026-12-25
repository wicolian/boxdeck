package main

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Deliberately never use an ambient remote Docker context.
func (h cleanupHost) dockerCommand(ctx context.Context, args ...string) (string, error) {
	return h.exec(ctx, h.home, "docker", append([]string{"--host", "unix:///var/run/docker.sock"}, args...)...)
}

var dockerSizeRE = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kKMGT]?)B$`)

func dockerBytes(s string) *int64 {
	m := dockerSizeRE.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	n, e := strconv.ParseFloat(m[1], 64)
	if e != nil {
		return nil
	}
	n *= map[string]float64{"": 1, "k": 1e3, "K": 1e3, "M": 1e6, "G": 1e9, "T": 1e12}[m[2]]
	if n >= 1<<63 {
		return nil
	}
	return observed(int64(n + 0.5))
}

type dockerInventory struct {
	Images     []struct{ ID, Repository, Tag, Containers, CreatedAt, Size string }
	Volumes    []struct{ Name, Links, Driver, Size string }
	BuildCache []struct{ ID, Size, CreatedAt, LastUsedAt, InUse, Shared string }
}

var imageIDRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var volumeNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func (h cleanupHost) docker(ctx context.Context) []cleanupItem {
	return h.dockerItems(ctx, "")
}

func (h cleanupHost) dockerItems(ctx context.Context, only string) []cleanupItem {
	raw, e := h.dockerCommand(ctx, "system", "df", "-v", "--format", "json")
	var inv dockerInventory
	if e != nil || json.Unmarshal([]byte(raw), &inv) != nil {
		return nil
	}
	var items []cleanupItem
	if (only == "" || only == "build") && len(inv.BuildCache) > 0 {
		i := candidate("build", "default", "Docker build cache", "Docker prunes unused build records from the local builder.", 1)
		i.stamp = fingerprint(inv.BuildCache)
		i.Bytes = observed(int64(0))
		for _, b := range inv.BuildCache {
			if b.InUse != "false" {
				i.block("A build may be using this cache")
			}
			if size := dockerBytes(b.Size); size == nil {
				i.Bytes = nil
			} else if i.Bytes != nil {
				*i.Bytes += *size
			}
			if at, e := time.Parse("2006-01-02 15:04:05 -0700 MST", b.LastUsedAt); e == nil && (i.LastUsed == nil || at.UnixMilli() > *i.LastUsed) {
				i.LastUsed = observed(at.UnixMilli())
			}
		}
		status, e := h.dockerCommand(ctx, "buildx", "history", "ls", "--builder", "default", "--format", "{{.Status}}")
		if e != nil {
			i.block("Cannot verify that the builder is idle")
		}
		for _, state := range strings.Fields(status) {
			switch strings.ToLower(state) {
			case "completed", "error", "canceled", "cancelled":
			default:
				i.block("A build may still be running")
			}
		}
		ps, e := h.exec(ctx, h.home, "ps", "-axo", "args=")
		if e != nil || ps == "" || strings.Contains(ps, "docker build") || strings.Contains(ps, "docker-buildx build") || strings.Contains(ps, "compose build") {
			i.block("Cannot verify that builds have stopped")
		}
		items = append(items, i)
	}
	if only == "build" {
		return items
	}
	if only == "volume" {
		inv.Images = nil
	}
	dangling := map[string]bool{}
	if len(inv.Images) > 0 {
		if out, e := h.dockerCommand(ctx, "image", "ls", "--no-trunc", "--quiet", "--filter", "dangling=true"); e == nil {
			for _, id := range strings.Fields(out) {
				dangling[id] = true
			}
		}
	}
	var grouped map[string]bool
	if only == "" && !h.automatic {
		var groups []cleanupItem
		groups, grouped = h.oldBuildGroups(ctx, inv)
		items = append(items, groups...)
	}
	refs := map[string]int{}
	for _, im := range inv.Images {
		refs[im.ID]++
	}
	for _, im := range inv.Images {
		if grouped[im.ID] || im.Containers != "0" || !imageIDRE.MatchString(im.ID) || refs[im.ID] != 1 || protectedName(im.Repository) {
			continue
		}
		i := candidate("image", im.ID, "Image "+im.Repository+":"+im.Tag, "This tagged image is unused. A local build might be its only copy.", 3)
		if im.Tag == "<none>" || im.Tag == "" {
			if !dangling[im.ID] {
				continue
			}
			i.Tier = 1
			i.Name = "Dangling image " + im.ID[7:19]
			i.Why = "Docker reports no tag and no container references."
		}
		i.Bytes = dockerBytes(im.Size)
		i.stamp = fingerprint(im, i.Tier)
		items = append(items, i)
	}
	if only == "image" {
		return items
	}
	var volumes []string
	for _, v := range inv.Volumes {
		if v.Driver == "local" && v.Links == "0" && volumeNameRE.MatchString(v.Name) && !protectedName(v.Name) {
			volumes = append(volumes, v.Name)
		}
	}
	if len(volumes) == 0 {
		return items
	}
	out, e := h.dockerCommand(ctx, append([]string{"volume", "inspect", "--format", "{{.Name}} {{.CreatedAt}} {{len .Options}}"}, volumes...)...)
	if e != nil {
		return items
	}
	created := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[2] == "0" && mindTime(f[1]) > 0 {
			created[f[0]] = f[1]
		}
	}
	for _, v := range inv.Volumes {
		at, ok := created[v.Name]
		if !ok {
			continue
		}
		i := candidate("volume", v.Name, "Volume "+v.Name, "No container uses this volume. It may hold a database. Confirm only after checking its contents.", 3)
		i.Bytes = dockerBytes(v.Size)
		i.stamp = fingerprint(v, at)
		items = append(items, i)
	}
	return items
}

// Group builds only for display. Each member keeps its original identity,
// revalidation and separate confirmation. No bulk deletion by prefix.
var buildSuffix = regexp.MustCompile(`(?:[:_-](?:[0-9]+|[0-9a-fA-F]{7,64}))(?::latest)?$`)

func groupBuildImages(items []cleanupItem) []cleanupItem {
	groups := map[string][]cleanupItem{}
	key := func(i cleanupItem) string {
		if i.kind != "image" || i.Tier != 3 {
			return ""
		}
		name := strings.TrimPrefix(i.Name, "Image ")
		base := buildSuffix.ReplaceAllString(name, "")
		if base == name {
			return ""
		}
		return base
	}
	for _, i := range items {
		if k := key(i); k != "" {
			groups[k] = append(groups[k], i)
		}
	}
	var result []cleanupItem
	for _, i := range items {
		k := key(i)
		members := groups[k]
		if len(members) < 2 {
			result = append(result, i)
			continue
		}
		if i.ID != members[0].ID {
			continue
		}
		row := candidate("group", k, k+" ("+strconv.Itoa(len(members))+" builds)", "Expand to inspect individual tagged images. Sizes may include shared layers.", 3)
		row.block("Confirm each build separately")
		row.Members = members
		row.Bytes = observed(int64(0))
		for _, member := range members {
			if member.Bytes == nil {
				row.Bytes = nil
				break
			}
			*row.Bytes += *member.Bytes
		}
		result = append(result, row)
	}
	return result
}
