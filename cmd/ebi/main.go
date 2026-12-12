//go:build linux

// Command ebi is a minimal rootless Linux container runtime.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ebi/internal/api"
	"ebi/internal/cgroups"
	"ebi/internal/container"
	"ebi/internal/features"
	"ebi/internal/process"
	"ebi/internal/runtime"
)

const usage = `usage:
  ebi run [options] [--] COMMAND [ARGS...]
  ebi doctor [--json] [--data-dir DIR]
  ebi api [--socket PATH] [--data-dir DIR] [--idle-timeout D] [--allow-root]
  ebi bridge [--socket PATH] [--data-dir DIR]
  ebi call METHOD [JSON_PARAMS]

api     serves the management API (JSON over a Unix socket, 0600, same user only)
bridge  relays stdin/stdout to the API socket (used by EBI Desktop through wsl.exe)
call    calls one API method and prints the JSON result, e.g. ebi call containers.list

run     runs COMMAND in new user, PID, UTS and mount namespaces.
        --rootfs DIR        isolated root filesystem (OverlayFS: DIR read-only + writable layer)
        --cpus N --memory SIZE --pids-limit N   cgroup v2 limits; --stats prints usage at exit
        --network host|none|bridge   none = isolated, loopback only; bridge needs --allow-root
        -p [hostip:]hostport:containerport      publish a TCP port (with none or bridge)
        -e KEY=VALUE        environment variable (repeatable)
doctor  probes which kernel features work here (user/PID/UTS/mount namespaces,
        /proc, OverlayFS, cgroups v2, network namespaces, seccomp). Exits 1 if a
        feature that 'run' requires is unavailable.
`

func main() {
	os.Exit(realMain(os.Args[1:]))
}

func realMain(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return process.ExitRuntimeFailure
	}
	switch args[0] {
	case "run":
		return runCmd(args[1:])
	case "init":
		return process.RunInit(args[1:])
	case "probe":
		if len(args) < 2 {
			return process.ExitRuntimeFailure
		}
		return features.RunChild(args[1], args[2:])
	case "doctor":
		return doctorCmd(args[1:])
	case "api":
		return apiCmd(args[1:])
	case "bridge":
		return bridgeCmd(args[1:])
	case "call":
		return callCmd(args[1:])
	case "monitor":
		return monitorCmd(args[1:])
	case "-h", "--help", "help":
		fmt.Print(usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "ebi: unknown command %q\n%s", args[0], usage)
		return process.ExitRuntimeFailure
	}
}

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func runCmd(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	hostname := fs.String("hostname", "ebi", "container hostname")
	allowRoot := fs.Bool("allow-root", false, "allow running as euid 0 (identity UID mapping, no rootless benefit)")
	rootfs := fs.String("rootfs", "", "root filesystem directory (mounted read-only under a writable OverlayFS layer)")
	dataDir := fs.String("data-dir", "", "data directory for writable layers (default $XDG_DATA_HOME/ebi or ~/.local/share/ebi)")
	cpus := fs.Float64("cpus", 0, "CPU limit, e.g. 0.5 (cgroup v2)")
	memory := fs.String("memory", "", "memory limit, e.g. 128m (cgroup v2)")
	pids := fs.Int64("pids-limit", 0, "maximum number of processes (cgroup v2)")
	stats := fs.Bool("stats", false, "print resource statistics when the container exits")
	netMode := fs.String("network", "host", "network mode: host, none (isolated, loopback only) or bridge (needs privileges)")
	var env, publish stringList
	fs.Var(&env, "env", "environment variable KEY=VALUE (repeatable)")
	fs.Var(&env, "e", "shorthand for --env")
	fs.Var(&publish, "publish", "publish a container TCP port: [hostip:]hostport:containerport (repeatable)")
	fs.Var(&publish, "p", "shorthand for --publish")
	if err := fs.Parse(args); err != nil {
		return process.ExitRuntimeFailure
	}
	limits := cgroups.Limits{CPUs: *cpus, Pids: *pids}
	if *memory != "" {
		m, err := cgroups.ParseMemory(*memory)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
			return process.ExitRuntimeFailure
		}
		limits.MemoryBytes = m
	}
	code, err := runtime.Run(runtime.Options{
		Hostname:  *hostname,
		Command:   fs.Args(),
		AllowRoot: *allowRoot,
		DataDir:   *dataDir,
		Rootfs:    *rootfs,
		Env:       env,
		Limits:    limits,
		Stats:     *stats,
		Network:   *netMode,
		Ports:     publish,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
	}
	return code
}

func doctorCmd(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
	dataDir := fs.String("data-dir", features.DefaultDataDir(), "directory whose filesystem is probed for OverlayFS")
	if err := fs.Parse(args); err != nil {
		return process.ExitRuntimeFailure
	}
	report := features.NewProber(*dataDir).Run(context.Background(), features.All)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(report)
	} else {
		features.WriteText(os.Stdout, report)
	}
	if !report.RequiredOK() {
		return 1
	}
	return 0
}

func commonAPIFlags(fs *flag.FlagSet) (socket, dataDir *string, allowRoot *bool) {
	socket = fs.String("socket", api.DefaultSocket(), "API socket path")
	dataDir = fs.String("data-dir", "", "data directory (default $XDG_DATA_HOME/ebi or ~/.local/share/ebi)")
	allowRoot = fs.Bool("allow-root", false, "allow running as euid 0 (identity UID mapping, no rootless benefit)")
	return
}

func resolveDataDir(d string) string {
	if d == "" {
		return features.DefaultDataDir()
	}
	return d
}

func apiCmd(args []string) int {
	fs := flag.NewFlagSet("api", flag.ContinueOnError)
	socket, dataDir, allowRoot := commonAPIFlags(fs)
	idle := fs.Duration("idle-timeout", 0, "exit after this long without clients (0 = never)")
	if err := fs.Parse(args); err != nil {
		return process.ExitRuntimeFailure
	}
	if os.Geteuid() == 0 && !*allowRoot {
		fmt.Fprintln(os.Stderr, "ebi: refusing to serve as root: EBI is rootless-first; run as an unprivileged user or pass --allow-root explicitly")
		return process.ExitRuntimeFailure
	}
	mgr := &container.Manager{DataDir: resolveDataDir(*dataDir), AllowRoot: *allowRoot}
	srv := &api.Server{
		Backend: &api.Handler{Mgr: mgr, Version: version, Socket: *socket},
		Socket:  *socket, Version: version, IdleTimeout: *idle,
		Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, "ebi api: "+f+"\n", a...) },
	}
	ln, err := srv.Listen()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
		return process.ExitRuntimeFailure
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := srv.Serve(ctx, ln); err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
		return process.ExitRuntimeFailure
	}
	return 0
}

func bridgeCmd(args []string) int {
	fs := flag.NewFlagSet("bridge", flag.ContinueOnError)
	socket, dataDir, allowRoot := commonAPIFlags(fs)
	if err := fs.Parse(args); err != nil {
		return process.ExitRuntimeFailure
	}
	if err := api.EnsureServer(*socket, *dataDir, *allowRoot); err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
		return process.ExitRuntimeFailure
	}
	if err := api.Bridge(*socket, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "ebi: bridge: %v\n", err)
		return process.ExitRuntimeFailure
	}
	return 0
}

func callCmd(args []string) int {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	socket, dataDir, allowRoot := commonAPIFlags(fs)
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 || fs.NArg() > 2 {
		fmt.Fprint(os.Stderr, "usage: ebi call [--socket PATH] METHOD [JSON_PARAMS]\n")
		return process.ExitRuntimeFailure
	}
	var params any
	if fs.NArg() == 2 {
		if err := json.Unmarshal([]byte(fs.Arg(1)), &params); err != nil {
			fmt.Fprintf(os.Stderr, "ebi: parameters are not valid JSON: %v\n", err)
			return process.ExitRuntimeFailure
		}
	}
	if err := api.EnsureServer(*socket, *dataDir, *allowRoot); err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
		return process.ExitRuntimeFailure
	}
	cl, err := api.Dial(*socket)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
		return process.ExitRuntimeFailure
	}
	defer cl.Close()
	var out json.RawMessage
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := cl.Call(ctx, fs.Arg(0), params, &out); err != nil {
		fmt.Fprintf(os.Stderr, "ebi: %v\n", err)
		return 1
	}
	var pretty bytes.Buffer
	json.Indent(&pretty, out, "", "  ")
	fmt.Println(pretty.String())
	return 0
}

func monitorCmd(args []string) int {
	fs := flag.NewFlagSet("monitor", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "")
	allowRoot := fs.Bool("allow-root", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return process.ExitRuntimeFailure
	}
	mgr := &container.Manager{DataDir: resolveDataDir(*dataDir), AllowRoot: *allowRoot}
	return mgr.RunMonitor(fs.Arg(0))
}

// version is overridden at build time: -ldflags "-X main.version=..."
var version = "0.4.0-dev"
