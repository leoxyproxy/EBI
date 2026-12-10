// Command ebi is a minimal rootless Linux container runtime.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"ebi/internal/features"
	"ebi/internal/process"
	"ebi/internal/runtime"
)

const usage = `usage:
  ebi run [--hostname NAME] [--allow-root] [--] COMMAND [ARGS...]
  ebi doctor [--json] [--data-dir DIR]

run     runs COMMAND in new user, PID, UTS and mount namespaces.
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
	case "-h", "--help", "help":
		fmt.Print(usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "ebi: unknown command %q\n%s", args[0], usage)
		return process.ExitRuntimeFailure
	}
}

func runCmd(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	hostname := fs.String("hostname", "ebi", "container hostname")
	allowRoot := fs.Bool("allow-root", false, "allow running as euid 0 (identity UID mapping, no rootless benefit)")
	if err := fs.Parse(args); err != nil {
		return process.ExitRuntimeFailure
	}
	code, err := runtime.Run(runtime.Options{
		Hostname:  *hostname,
		Command:   fs.Args(),
		AllowRoot: *allowRoot,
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
