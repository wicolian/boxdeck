package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLaunchFailuresOnlyStoppedInstalledJobs(t *testing.T) {
	const rows = `PID Status Label
- 1 com.apple.BackgroundTask
- 78 org.example.backup
- 2 org.example.transient
312 1 org.example.running
- 0 org.example.clean
- -15 org.example.stopped
- -9 org.example.killed
- bad org.example.unknown
- 1 org.example.sync
`
	installed := map[string]bool{
		"com.apple.BackgroundTask": true,
		"org.example.backup":       true,
		"org.example.running":      true,
		"org.example.clean":        true,
		"org.example.stopped":      true,
		"org.example.killed":       true,
		"org.example.unknown":      true,
		"org.example.sync":         true,
	}
	if got := parseLaunchFailures(rows, installed); !slices.Equal(got, []string{"org.example.backup", "org.example.sync"}) {
		t.Errorf("unexpected launchd failures %v", got)
	}
	if got := parseLaunchFailures(rows, map[string]bool{}); got == nil || len(got) != 0 {
		t.Errorf("no installed jobs should yield an empty failure list, got %#v", got)
	}
}

func TestLaunchLabelsRequireReadablePlistMetadata(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	for _, name := range []string{"renamed.plist", "ignored.plist.bak"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := installedLaunchLabels(t.Context(), dir); got != nil {
		t.Fatal("missing plutil should leave service health unknown")
	}
	const plutil = `#!/bin/sh
for file do :; done
case "$file" in
 */renamed.plist) echo org.example.backup ;;
 *) echo org.example.uninstalled ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "plutil"), []byte(plutil), 0700); err != nil {
		t.Fatal(err)
	}
	got := installedLaunchLabels(t.Context(), filepath.Join(dir, "missing"), dir)
	if len(got) != 1 || !got["org.example.backup"] {
		t.Fatalf("expected the installed plist label, got %v", got)
	}
}
