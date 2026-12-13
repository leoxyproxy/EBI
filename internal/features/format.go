//go:build linux

package features

import (
	"fmt"
	"io"
)

// WriteText renders a report for humans.
func WriteText(w io.Writer, r Report) {
	e := r.Environment
	wsl := "no"
	if e.WSL {
		wsl = "yes"
	}
	fmt.Fprintf(w, "ebi doctor\n  kernel: %s   WSL: %s   euid: %d\n  data dir: %s (%s)\n\n", e.Kernel, wsl, e.EUID, e.DataDir, e.DataDirFS)
	for _, f := range r.Features {
		tag := map[State]string{Supported: "ok         ", Unsupported: "UNSUPPORTED", Unknown: "unknown    "}[f.State]
		req := ""
		if f.Required {
			req = " (required)"
		}
		fmt.Fprintf(w, "  [%s] %s%s\n", tag, f.Name, req)
		if f.Reason != "" {
			fmt.Fprintf(w, "      %s\n", f.Reason)
		}
		if f.Remediation != "" && f.State != Supported {
			fmt.Fprintf(w, "      fix: %s\n", f.Remediation)
		}
	}
	if r.RequiredOK() {
		fmt.Fprintln(w, "\nrequired features: all supported")
	} else {
		fmt.Fprintln(w, "\nrequired features: MISSING, `ebi run` will refuse to start")
	}
}
