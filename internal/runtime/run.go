//go:build linux

// Package runtime orchestrates a foreground container run from the host side.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"ebi/internal/cgroups"
	"ebi/internal/features"
	"ebi/internal/filesystem"
	"ebi/internal/namespaces"
	"ebi/internal/network"
	"ebi/internal/process"
)

const (
	sysctlRoot  = "/proc/sys"
	stopGrace   = 10 * time.Second
	initArgv0   = "ebi-init"
	selfExePath = "/proc/self/exe"
)

// Network modes.
const (
	NetHost   = "host"   // share the host network namespace (default)
	NetNone   = "none"   // isolated namespace, loopback only
	NetBridge = "bridge" // isolated namespace on the ebi0 bridge via a veth pair (needs privileges)
)

// Options configures one container run.
type Options struct {
	Hostname  string
	Command   []string
	AllowRoot bool
	DataDir   string
	Rootfs    string
	Env       []string
	Limits    cgroups.Limits
	Stats     bool
	Network   string
	Ports     []string

	// Managed is set by the container monitor (API-created containers).
	Managed *Managed
}

// Managed adapts Run to a persistent, API-managed container: the directory
// already exists and outlives the run, output goes to the supplied writers,
// and there is no terminal.
type Managed struct {
	Layout filesystem.Layout
	// Lock is held by the caller for the whole run.
	Lock           *os.File
	Stdout, Stderr io.Writer
	// BestEffortStats tries to put the container in a cgroup for statistics
	// even without limits; if that is impossible the reason is reported in
	// Running.StatsNote instead of failing the run.
	BestEffortStats bool
	// OnRunning is called once the workload is running.
	OnRunning func(Running)
	// OnFinished is called after the workload exits, before the cgroup is removed.
	OnFinished func(*cgroups.Stats)
}

// Running describes a started managed container.
type Running struct {
	InitPID   int
	CgroupDir string
	IP        string
	StatsNote string
}

// Run starts the container and blocks until it exits. It returns the exit
// code to use; a non-nil error describes a runtime failure (not a non-zero
// workload exit).
func Run(opts Options) (int, error) {
	fail := func(err error) (int, error) { return process.ExitRuntimeFailure, err }

	euid := os.Geteuid()
	if euid == 0 && !opts.AllowRoot {
		return fail(errors.New("refusing to run as root: EBI is rootless-first; run as an unprivileged user or pass --allow-root explicitly"))
	}
	if len(opts.Command) == 0 {
		return fail(errors.New("no command given"))
	}
	if err := namespaces.ValidateHostname(opts.Hostname); err != nil {
		return fail(err)
	}
	netMode := opts.Network
	if netMode == "" {
		netMode = NetHost
	}
	if netMode != NetHost && netMode != NetNone && netMode != NetBridge {
		return fail(fmt.Errorf("unknown --network %q (host, none or bridge)", netMode))
	}
	var ports []network.PortMapping
	for _, s := range opts.Ports {
		pm, err := network.ParsePort(s)
		if err != nil {
			return fail(err)
		}
		ports = append(ports, pm)
	}
	if len(ports) > 0 && netMode == NetHost {
		return fail(errors.New("--publish needs --network none or bridge: with --network host the workload already uses the host's ports"))
	}
	for _, kv := range opts.Env {
		if !strings.Contains(kv, "=") || strings.HasPrefix(kv, "=") {
			return fail(fmt.Errorf("invalid --env %q (want KEY=VALUE)", kv))
		}
	}
	limits := opts.Limits
	limits.Accounting = opts.Stats
	if err := limits.Validate(); err != nil {
		return fail(err)
	}
	managed := opts.Managed
	warn := io.Writer(os.Stderr)
	if managed != nil {
		if managed.Stderr != nil {
			warn = managed.Stderr
		}
		if opts.DataDir == "" || opts.Rootfs == "" {
			return fail(errors.New("managed containers need a data directory and a rootfs"))
		}
	}
	statsNote := ""
	if managed != nil && managed.BestEffortStats && !limits.Any() {
		// Statistics are wanted but not required: decide now, say why if not.
		if err := features.NewProber("").Require(context.Background(), features.CgroupV2); err != nil {
			statsNote = "statistics unavailable: " + brief(err)
		} else {
			limits.Accounting = true
		}
	}

	// Which host-side state does this run need?
	needLayout := managed != nil || opts.Rootfs != "" || netMode == NetBridge || limits.NeedsCgroup()
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = features.DefaultDataDir()
	}
	if needLayout {
		d, err := filesystem.ValidateDataDir(dataDir)
		if err != nil {
			return fail(err)
		}
		dataDir = d
	}
	var rootfs string
	if opts.Rootfs != "" {
		r, err := filesystem.ValidateRootfs(dataDir, opts.Rootfs)
		if err != nil {
			return fail(err)
		}
		rootfs = r
	}

	// Detect unavailable kernel features before doing anything else. Probes
	// attempt the real operations, so a pass means the run can start.
	need := append([]string{}, features.RunRequired...)
	if rootfs != "" {
		need = append(need, features.OverlayFS)
	}
	if limits.NeedsCgroup() {
		need = append(need, features.CgroupV2)
	}
	if netMode != NetHost {
		need = append(need, features.NetworkNamespace)
	}
	if netMode == NetBridge {
		need = append(need, features.VethHostLink)
	}
	probeDir := ""
	if rootfs != "" {
		probeDir = dataDir
	}
	if err := features.NewProber(probeDir).Require(context.Background(), need...); err != nil {
		return fail(err)
	}

	// Per-container directory (writable layer, lock, address record).
	var layout filesystem.Layout
	if managed != nil {
		layout = managed.Layout
		defer os.Remove(filepath.Join(layout.Dir, "ip")) // a stopped container keeps its directory, not its address
	} else if needLayout {
		if _, err := filesystem.Prune(dataDir); err != nil {
			return fail(fmt.Errorf("prune stale containers: %w", err))
		}
		l, lock, err := filesystem.Create(dataDir)
		if err != nil {
			return fail(err)
		}
		layout = l
		defer layout.Remove(lock) // runs last (after cgroup and network cleanup)
	}

	// cgroup (created before the container so it can start inside it).
	var cg *cgroups.Cgroup
	if limits.NeedsCgroup() {
		c, err := cgroups.Create(cgroups.Options{IsLive: func(id string) bool { return filesystem.IsLive(dataDir, id) }}, layout.ID, limits)
		if err != nil {
			if managed != nil && managed.BestEffortStats && !opts.Limits.Any() {
				statsNote = "statistics unavailable: " + brief(err)
				c = nil
			} else {
				return fail(err)
			}
		}
		cg = c
		if cg != nil {
			defer cg.Remove()
		}
		for _, w := range cgWarnings(cg) {
			fmt.Fprintf(warn, "ebi: warning: %s\n", w)
		}
	}

	statusR, statusW, err := os.Pipe()
	if err != nil {
		return fail(err)
	}
	defer statusR.Close()
	lifeR, lifeW, err := os.Pipe()
	if err != nil {
		statusW.Close()
		return fail(err)
	}
	// The write end must stay open until init has exited; closing it is the
	// parent-death signal init listens for.
	defer lifeW.Close()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		statusW.Close()
		lifeR.Close()
		return fail(err)
	}
	ctlParent, ctlChild := os.NewFile(uintptr(fds[0]), "control-parent"), os.NewFile(uintptr(fds[1]), "control-child")

	args := []string{"init", "--hostname", opts.Hostname, "--net", netMode}
	if rootfs != "" {
		args = append(args, "--rootfs", rootfs, "--ctr-dir", layout.Dir)
	}
	for _, kv := range opts.Env {
		args = append(args, "--env", kv)
	}
	args = append(args, "--")
	args = append(args, opts.Command...)

	cmd := exec.Command(selfExePath, args...)
	cmd.Args[0] = initArgv0
	cmd.Env = append(os.Environ(), process.InitEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if managed != nil { // no terminal; output goes to the container's log
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, managed.Stdout, managed.Stderr
	}
	cmd.ExtraFiles = []*os.File{statusW, lifeR, ctlChild} // become fds 3, 4, 5
	flags := uintptr(namespaces.CloneFlags)
	if netMode != NetHost {
		flags |= syscall.CLONE_NEWNET
	}
	cmd.SysProcAttr = namespaces.SysProcAttrFlags(flags, os.Getuid(), os.Getgid())
	if cg != nil {
		cmd.SysProcAttr.UseCgroupFD = true
		cmd.SysProcAttr.CgroupFD = int(cg.File().Fd())
	}

	// Arm signal capture before the child exists so none is lost.
	sigc := make(chan os.Signal, 8)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigc)

	if err := namespaces.Start(cmd); err != nil {
		statusW.Close()
		lifeR.Close()
		ctlChild.Close()
		ctlParent.Close()
		err = namespaces.ClassifyCloneError(err)
		if cg != nil {
			err = fmt.Errorf("%w (starting inside cgroup %s also needs kernel 5.7+ and write access to it)", err, cg.Dir)
		}
		return fail(err)
	}
	statusW.Close()
	lifeR.Close()
	ctlChild.Close()
	ctl, err := network.NewControl(ctlParent)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return fail(err)
	}
	defer ctl.Close()

	stop := make(chan struct{})
	fwdDone := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(stop); <-fwdDone }) }
	go forward(cmd.Process, sigc, stop, fwdDone)

	statusCh := make(chan process.Status, 1)
	go func() {
		var st process.Status
		if err := json.NewDecoder(statusR).Decode(&st); err != nil {
			close(statusCh) // init exited without reporting
			return
		}
		statusCh <- st
	}()

	// abort stops a container whose host-side setup failed.
	abort := func(err error) (int, error) {
		cmd.Process.Kill()
		cmd.Wait()
		finish()
		return fail(err)
	}

	// Bridge network: host side of the veth pair, address, default route.
	var containerIP string
	if netMode == NetBridge {
		hostIf := network.HostVethName(layout.ID)
		defer network.WithLock(dataDir, func() error {
			network.DeleteLink(hostIf)
			network.RemoveBridgeIfEmpty(network.BridgeName, 2*time.Second)
			return nil
		})
		var cfg network.NetConfig
		err := network.WithLock(dataDir, func() error {
			subnet, gw := network.Subnet()
			ones, _ := subnet.Mask.Size()
			if err := network.EnsureBridge(network.BridgeName, gw, ones); err != nil {
				return err
			}
			ip, err := network.Allocate(dataDir, layout.Dir, subnet, gw, func(d string) bool { return filesystem.IsLive(dataDir, filepath.Base(d)) })
			if err != nil {
				return err
			}
			if err := network.AttachVeth(network.BridgeName, hostIf, network.ContainerIf, cmd.Process.Pid); err != nil {
				return err
			}
			cfg = network.NetConfig{Iface: network.ContainerIf, IP: ip.String(), Prefix: ones, Gateway: gw.String()}
			return nil
		})
		if err != nil {
			return abort(fmt.Errorf("network setup: %w", err))
		}
		if err := ctl.SendNetConfig(cfg); err != nil {
			return abort(fmt.Errorf("network configuration: %w", err))
		}
		containerIP = cfg.IP
	}

	// Wait until init reports that the workload runs (or that setup failed).
	st, reported := <-statusCh
	var fw *network.Forwarder
	var fwErr error
	if reported && !st.IsError() && len(ports) > 0 {
		target := "127.0.0.1"
		if containerIP != "" {
			target = containerIP
		}
		if fw, fwErr = network.StartForwarders(ctl, target, ports); fwErr != nil {
			cmd.Process.Kill()
		}
	}

	if managed != nil && managed.OnRunning != nil && reported && !st.IsError() {
		r := Running{InitPID: cmd.Process.Pid, IP: containerIP, StatsNote: statsNote}
		if cg != nil {
			r.CgroupDir = cg.Dir
		}
		managed.OnRunning(r)
	}

	waitErr := cmd.Wait()
	finish()
	if fw != nil {
		fw.Close()
	}

	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return fail(waitErr)
	}
	code := exitCode(cmd.ProcessState)

	if cg != nil {
		s := cg.Stats()
		if managed != nil && managed.OnFinished != nil {
			managed.OnFinished(&s)
		}
		if opts.Stats && managed == nil {
			b, _ := json.Marshal(s)
			fmt.Fprintf(os.Stderr, "ebi: stats: %s\n", b)
		}
		if s.OOMKills > 0 {
			fmt.Fprintf(warn, "ebi: the container was killed for exceeding its memory limit (%d oom kill(s))\n", s.OOMKills)
		}
	} else if managed != nil && managed.OnFinished != nil {
		managed.OnFinished(nil)
	}

	switch {
	case fwErr != nil:
		return fail(fwErr)
	case !reported:
		return fail(fmt.Errorf("init exited (code %d) before reporting status", code))
	case st.IsError():
		if code == 0 {
			code = process.ExitRuntimeFailure
		}
		hint := namespaces.SetupHint(sysctlRoot, st.Stage, syscall.Errno(st.Errno))
		return code, fmt.Errorf("container setup failed at stage %q: %s%s", st.Stage, st.Message, hint)
	}
	return code, nil
}

// forward relays termination signals to init. SIGTERM arms a grace timer that
// SIGKILLs init (and with it the whole PID namespace); a second SIGTERM kills
// immediately. SIGINT and SIGHUP are relayed as-is.
func forward(p *os.Process, sigc <-chan os.Signal, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	termSeen := false
	for {
		select {
		case sig := <-sigc:
			if sig == syscall.SIGTERM {
				if termSeen {
					p.Kill()
					continue
				}
				termSeen = true
				timer = time.AfterFunc(stopGrace, func() { p.Kill() })
			}
			p.Signal(sig)
		case <-stop:
			return
		}
	}
}

func cgWarnings(cg *cgroups.Cgroup) []string {
	if cg == nil {
		return nil
	}
	return cg.Warnings
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// brief is a one-line description of an error for status notes.
func brief(err error) string {
	var ue *features.UnavailableError
	if errors.As(err, &ue) {
		return ue.Brief()
	}
	return firstLine(err.Error())
}

func exitCode(ps *os.ProcessState) int {
	if c := ps.ExitCode(); c >= 0 {
		return c
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok {
		return process.ExitCode(ws)
	}
	return process.ExitRuntimeFailure
}
