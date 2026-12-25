package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// One transient view per preview, a fresh view for each selected folder.
// Never keep entire environment records or command lines in preview state.
type cleanupActivity struct {
	references map[string]bool
	tools      map[string]bool
	unknown    bool
	npmReader  bool
}

// Linux exposes process age, but npm and pnpm do not expose whether an
// exec launcher is still installing. Unknown age is treated as a new launch.
func (a *cleanupActivity) noteTool(argv []string, base string, uptime float64) {
	for idx, arg := range argv {
		words := strings.Fields(arg)
		if len(words) == 0 {
			continue
		}
		name := filepath.Base(words[0])
		var tool string
		switch name {
		case "go", "gofmt":
			a.tools["go"] = true
			continue
		case "npm", "npm-cli.js", "npm.js", "npx", "npx-cli.js", "npx.js":
			tool = "npm"
		case "pnpm", "pnpm.cjs", "pnpm.js", "pnpx", "pnpx.cjs":
			tool = "pnpm"
		default:
			continue
		}
		args := append(words[1:], argv[idx+1:]...)
		writer := false
		launcher := strings.HasPrefix(name, "npx") || strings.HasPrefix(name, "pnpx")
		if !launcher {
			for _, v := range args {
				switch v {
				case "install", "i", "ci", "add", "update", "up", "upgrade", "dedupe", "rebuild", "remove", "rm", "uninstall", "prune", "fetch", "import", "install-test", "cache", "store", "server", "server-start", "link", "unlink", "publish", "patch-commit":
					writer = true
				case "dlx", "exec", "x", "npx":
					launcher = true
				case "dev", "run", "start", "test", "list", "ls", "help", "view", "why", "outdated":
				default:
					continue
				}
				break
			}
		}
		if launcher {
			stat, e := parseProcStat(readFile(filepath.Join(base, "stat")))
			writer = e != nil || stat.Start == 0 || uptime-float64(stat.Start)/100 < 600
		} else if len(args) == 0 {
			writer = true
		}
		if writer {
			a.tools[tool] = true
		} else if tool == "npm" {
			a.npmReader = true
		}
	}
}

func processUID(status string) string {
	for _, line := range strings.Split(status, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "Uid:" {
			return f[1]
		}
	}
	return ""
}

// Only permission failures on these specific helpers may be excused.
// An argv mention or a matching process title alone is never sufficient.
func (h cleanupHost) knownHelper(base string, cmd []byte) bool {
	stat, err := parseProcStat(readFile(filepath.Join(base, "stat")))
	if err != nil || strconv.Itoa(stat.PID) != filepath.Base(base) || len(cmd) == 0 {
		return false
	}
	argv := strings.Split(string(cmd), "\x00")
	exe := filepath.Base(argv[0])
	switch stat.Name {
	case "systemd":
		return stat.PPID == 1 && exe == "systemd" && len(argv) > 1 && argv[1] == "--user"
	case "gpg-agent", "ssh-agent":
		return exe == stat.Name
	case "(sd-pam)", "sd-pam", "sshd", "sshd-session":
		parent := filepath.Join(h.proc, strconv.Itoa(stat.PPID))
		p, e := parseProcStat(readFile(filepath.Join(parent, "stat")))
		if e != nil || p.PID != stat.PPID || p.PID <= 1 {
			return false
		}
		uid := processUID(readFile(filepath.Join(parent, "status")))
		if stat.Name == "sshd" || stat.Name == "sshd-session" {
			return uid == "0" && (p.Name == "sshd" || p.Name == "sshd-session") && (exe == stat.Name || strings.HasPrefix(argv[0], stat.Name+": "))
		}
		return (exe == "(sd-pam)" || exe == "sd-pam") && p.Name == "systemd" && uid == strconv.Itoa(os.Getuid()) && h.knownHelper(parent, []byte(readFile(filepath.Join(parent, "cmdline"))))
	}
	return false
}

func (h cleanupHost) activity(ctx context.Context) *cleanupActivity {
	if h.active != nil {
		return h.active
	}
	a := &cleanupActivity{references: map[string]bool{}, tools: map[string]bool{}}
	note := func(value string) {
		for _, v := range strings.FieldsFunc(value, func(r rune) bool { return r == 0 || r == '\n' || r == ':' || r == '=' }) {
			for _, root := range []string{h.home, h.tmp} {
				if root == "" {
					continue
				}
				remaining := v
				for {
					pos := strings.Index(remaining, root+"/")
					if pos < 0 {
						break
					}
					a.references[strings.Clone(remaining[pos:])] = true
					remaining = remaining[pos+len(root)+1:]
				}
			}
		}
	}
	entries, e := os.ReadDir(h.proc)
	if e != nil {
		a.unknown = true
		return a
	}
	me := strconv.Itoa(os.Getuid())
	var uptime float64
	if fields := strings.Fields(readFile(filepath.Join(h.proc, "uptime"))); len(fields) > 0 {
		uptime = number(fields[0])
	}
	for _, entry := range entries {
		if integer(entry.Name()) < 1 {
			continue
		}
		if ctx.Err() != nil {
			a.unknown = true
			break
		}
		base := filepath.Join(h.proc, entry.Name())
		status, e := os.ReadFile(filepath.Join(base, "status"))
		if e != nil {
			if _, err := os.Stat(base); !os.IsNotExist(err) {
				a.unknown = true
			}
			continue
		}
		own, zombie := false, false
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "Uid:") {
				fields := strings.Fields(line)
				own = len(fields) > 1 && fields[1] == me
			}
			if strings.HasPrefix(line, "State:") {
				zombie = strings.Contains(line, "(zombie)")
			}
		}
		if zombie {
			continue
		}
		missing, deniedOnly := false, true
		markMissing := func(e error) { missing = true; deniedOnly = deniedOnly && os.IsPermission(e) }
		for _, key := range []string{"cwd", "exe"} {
			p, err := os.Readlink(filepath.Join(base, key))
			if err != nil {
				markMissing(err)
				continue
			}
			note(p)
		}
		argv, e := os.ReadFile(filepath.Join(base, "cmdline"))
		if e != nil {
			markMissing(e)
		} else {
			a.noteTool(strings.Split(strings.TrimRight(string(argv), "\x00"), "\x00"), base, uptime)
			note(string(argv))
		}
		env, e := os.ReadFile(filepath.Join(base, "environ"))
		if e != nil {
			markMissing(e)
		} else {
			note(string(env))
		}
		fdDir := filepath.Join(base, "fd")
		fds, e := os.ReadDir(fdDir)
		if e != nil {
			markMissing(e)
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			// A file or the scanner's own directory handle may have just closed.
			if err != nil {
				if !os.IsNotExist(err) {
					markMissing(err)
				}
				continue
			}
			note(target)
		}
		if missing && own && !(deniedOnly && h.knownHelper(base, argv)) {
			if _, err := os.Stat(base); !os.IsNotExist(err) {
				a.unknown = true
			}
		}
	}
	return a
}

func (h cleanupHost) useReason(ctx context.Context, path, tool string) string {
	a := h.activity(ctx)
	if a.tools[tool] {
		return "In use: " + tool + " is running"
	}
	for ref := range a.references {
		if suffix, ok := strings.CutPrefix(ref, path); ok && (suffix == "" || strings.ContainsRune("/ \t\"';&", rune(suffix[0]))) {
			return "In use: a process references this folder"
		}
	}
	if a.unknown {
		return "In use: could not check all owner processes"
	}
	return ""
}

func (h cleanupHost) highPressure() bool {
	fields := strings.Fields(readFile(filepath.Join(h.proc, "pressure", "io")))
	if len(fields) == 0 || fields[0] != "some" {
		return false
	}
	for _, field := range fields[1:] {
		if field == "full" {
			break
		}
		if value, ok := strings.CutPrefix(field, "avg60="); ok {
			n, err := strconv.ParseFloat(value, 64)
			return err != nil || n > 20
		}
	}
	return false
}
