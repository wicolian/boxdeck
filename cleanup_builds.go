package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type taggedBuild struct {
	id      string
	created time.Time
	tags    []string
}

var buildTagRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9./:_-]*:[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func buildRepo(tag string) string { return tag[:strings.LastIndexByte(tag, ':')] }

// Inspect image identity, tags and creation time only. A digest can exist even for local builds.
func (h cleanupHost) inspectBuilds(ctx context.Context, refs []string) map[string]taggedBuild {
	const format = `{{.Id}} {{.Created}} {{len .RepoTags}} {{range .RepoTags}}{{.}} {{end}}`
	out, err := h.dockerCommand(ctx, append([]string{"image", "inspect", "--format", format}, refs...)...)
	if err != nil {
		return nil
	}
	builds := map[string]taggedBuild{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || !imageIDRE.MatchString(f[0]) || strconv.Itoa(len(f)-3) != f[2] {
			return nil
		}
		at, e := time.Parse(time.RFC3339Nano, f[1])
		if e != nil || at.IsZero() {
			return nil
		}
		b := taggedBuild{f[0], at, f[3:]}
		for _, tag := range b.tags {
			if !buildTagRE.MatchString(tag) {
				return nil
			}
			if prev, ok := builds[tag]; ok && prev.id != b.id {
				return nil
			}
			builds[tag] = b
		}
	}
	return builds
}

// For each exact repository keep three distinct image IDs. A build that has
// several aliases must pass the retention policy in every repository.
func retainedTags(builds map[string]taggedBuild) map[string][]string {
	var tags []string
	for tag, b := range builds {
		if !b.created.After(time.Now()) {
			tags = append(tags, tag)
		}
	}
	sort.Strings(tags)
	sort.SliceStable(tags, func(i, j int) bool { return builds[tags[i]].created.After(builds[tags[j]].created) })
	keep := map[string][]string{}
	for _, tag := range tags {
		repo := buildRepo(tag)
		if len(keep[repo]) < 3 && !slices.ContainsFunc(keep[repo], func(t string) bool { return builds[t].id == builds[tag].id }) {
			keep[repo] = append(keep[repo], tag)
		}
	}
	return keep
}

func (b taggedBuild) guards(builds map[string]taggedBuild, keep map[string][]string) []string {
	if time.Since(b.created) <= 72*time.Hour {
		return nil
	}
	var guards []string
	for _, tag := range b.tags {
		repo := buildRepo(tag)
		if protectedName(repo) || protectedName(tag) || strings.HasSuffix(tag, ":latest") || len(keep[repo]) != 3 {
			return nil
		}
		for _, newer := range keep[repo] {
			if !b.created.Before(builds[newer].created) {
				return nil
			}
			if !slices.Contains(guards, newer) {
				guards = append(guards, newer)
			}
		}
	}
	return guards
}

func (h cleanupHost) unusedBuild(ctx context.Context, id string) bool {
	// Docker's ancestor filter includes containers created from descendants.
	out, err := h.dockerCommand(ctx, "container", "ls", "--all", "--quiet", "--filter", "ancestor="+id)
	return err == nil && strings.TrimSpace(out) == ""
}

func (h cleanupHost) oldBuildGroups(ctx context.Context, inv dockerInventory) ([]cleanupItem, map[string]bool) {
	sizes := map[string]*int64{}
	used := map[string]bool{}
	var refs []string
	for _, im := range inv.Images {
		if !imageIDRE.MatchString(im.ID) || !buildTagRE.MatchString(im.Repository+":"+im.Tag) {
			continue
		}
		if _, ok := sizes[im.ID]; !ok {
			refs = append(refs, im.ID)
		}
		sizes[im.ID] = dockerBytes(im.Size)
		used[im.ID] = used[im.ID] || im.Containers != "0"
	}
	if len(refs) < 4 {
		return nil, nil
	}
	builds := h.inspectBuilds(ctx, refs)
	keep := retainedTags(builds)
	grouped := map[string]bool{}
	groups := map[string]*cleanupItem{}
	checked := map[string]bool{}
	for tag, b := range builds {
		if _, ok := sizes[b.id]; !ok || used[b.id] || ctx.Err() != nil {
			continue
		}
		guards := b.guards(builds, keep)
		if len(guards) == 0 {
			continue
		}
		if !checked[b.id] {
			checked[b.id] = true
			if !h.unusedBuild(ctx, b.id) {
				used[b.id] = true
				continue
			}
		}
		repo := buildRepo(tag)
		group := groups[repo]
		if group == nil {
			g := candidate("old-builds", repo, "Old builds of "+repo, "Keep the newest three builds and latest. Shared layers and other tags can reduce the space freed.", 2)
			g.ButtonOnly = true
			g.Bytes = observed(int64(0))
			group = &g
			groups[repo] = group
		}
		member := candidate("old-tag", tag, tag, "Build more than 72 hours old.", 2)
		member.ButtonOnly = true
		member.block("Included in the repository group")
		member.keepTags = guards
		member.stamp = fingerprint(b.id, b.created)
		member.ID = fingerprint(tag, member.stamp)[:24]
		member.Bytes = sizes[b.id]
		group.Members = append(group.Members, member)
		if slices.ContainsFunc(b.tags, func(t string) bool { return buildRepo(t) != repo }) {
			// Removing only this repository's tags leaves another reference.
			group.Bytes = nil
		} else if !grouped[b.id] {
			if member.Bytes == nil {
				group.Bytes = nil
			} else if group.Bytes != nil {
				*group.Bytes += *member.Bytes
			}
		}
		grouped[b.id] = true
	}
	var result []cleanupItem
	for repo, g := range groups {
		sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].Name < g.Members[j].Name })
		g.ID = fingerprint(g.kind, repo, g.Members)[:24]
		result = append(result, *g)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, grouped
}

func (h cleanupHost) removeOldBuilds(ctx context.Context, group cleanupItem) (string, string) {
	if h.automatic || !group.ButtonOnly {
		return "skipped", "Requires a manual preview"
	}
	removed := 0
	for _, member := range group.Members {
		if ctx.Err() != nil {
			break
		}
		builds := h.inspectBuilds(ctx, append(slices.Clone(member.keepTags), member.key))
		b, ok := builds[member.key]
		if !ok || member.stamp != fingerprint(b.id, b.created) || len(b.guards(builds, retainedTags(builds))) == 0 || !h.unusedBuild(ctx, b.id) {
			continue
		}
		if _, err := h.dockerCommand(ctx, "image", "rm", "--no-prune", member.key); err == nil {
			removed++
		}
	}
	if removed == 0 {
		return "skipped", "All builds changed, became referenced or could not be verified"
	}
	return "removed", fmt.Sprintf("Removed %d of %d tags", removed, len(group.Members))
}
