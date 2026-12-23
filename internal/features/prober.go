//go:build linux

package features

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"ebi/internal/namespaces"
	"ebi/internal/network"
)

// Prober runs probes. Zero-valued fields take production defaults from
// NewProber; tests override them.
type Prober struct {
	DataDir        string
	SelfExe        string
	SysctlRoot     string
	CgroupRoot     string
	SelfCgroupFile string
	OSReleaseFile  string
	Statfs         func(path string) (int64, error)
	Timeout        time.Duration

	cache map[string]Result
}

// NewProber returns a Prober using the real system.
func NewProber(dataDir string) *Prober {
	return &Prober{
		DataDir:        dataDir,
		SelfExe:        "/proc/self/exe",
		SysctlRoot:     "/proc/sys",
		CgroupRoot:     "/sys/fs/cgroup",
		SelfCgroupFile: "/proc/self/cgroup",
		OSReleaseFile:  "/proc/sys/kernel/osrelease",
		Statfs:         realStatfs,
		Timeout:        10 * time.Second,
	}
}

// DefaultDataDir is $XDG_DATA_HOME/ebi or ~/.local/share/ebi.
func DefaultDataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "ebi")
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".local", "share", "ebi")
	}
	return filepath.Join(os.TempDir(), "ebi")
}

var probes map[string]func(*Prober, context.Context) Result

// Assigned in init to avoid an initialization cycle (probes call eval).
func init() {
	probes = map[string]func(*Prober, context.Context) Result{
		UserNamespace: (*Prober).userNS,
		PIDNamespace: func(p *Prober, c context.Context) Result {
			return p.nsProbe(c, PIDNamespace, syscall.CLONE_NEWPID, "pid")
		},
		UTSNamespace: func(p *Prober, c context.Context) Result {
			return p.nsProbe(c, UTSNamespace, syscall.CLONE_NEWUTS, "uts")
		},
		MountNamespace: func(p *Prober, c context.Context) Result {
			return p.nsProbe(c, MountNamespace, syscall.CLONE_NEWNS, "mnt")
		},
		ProcfsMount: (*Prober).procfs,
		NetworkNamespace: func(p *Prober, c context.Context) Result {
			return p.nsProbe(c, NetworkNamespace, syscall.CLONE_NEWNET, "noop")
		},
		OverlayFS:          (*Prober).overlay,
		CgroupV2:           (*Prober).cgroupV2,
		CgroupV2Delegation: (*Prober).cgroupDelegation,
		Seccomp:            (*Prober).seccomp,
		VethHostLink:       (*Prober).veth,
	}
}

// Run probes the named features (in canonical order) and returns a report.
func (p *Prober) Run(ctx context.Context, names []string) Report {
	p.cache = map[string]Result{}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	required := map[string]bool{}
	for _, n := range RunRequired {
		required[n] = true
	}
	rep := Report{Environment: p.environment()}
	for _, n := range All {
		if !want[n] {
			continue
		}
		r := p.eval(ctx, n)
		r.Required = required[n]
		rep.Features = append(rep.Features, r)
	}
	return rep
}

// Require probes the named features and returns an error unless all of them
// are supported. `ebi run` uses it with exactly the features its flags need.
func (p *Prober) Require(ctx context.Context, names ...string) error {
	rep := p.Run(ctx, names)
	for i := range rep.Features {
		rep.Features[i].Required = true
	}
	return rep.Err()
}

// eval runs a probe once per Run; dependent probes share results.
func (p *Prober) eval(ctx context.Context, name string) Result {
	if p.cache == nil {
		p.cache = map[string]Result{}
	}
	if r, ok := p.cache[name]; ok {
		return r
	}
	r := probes[name](p, ctx)
	r.Name = name
	p.cache[name] = r
	return r
}

func (p *Prober) environment() Environment {
	rel, _ := os.ReadFile(p.OSReleaseFile)
	env := Environment{
		Kernel:  strings.TrimSpace(string(rel)),
		EUID:    os.Geteuid(),
		DataDir: p.DataDir,
	}
	env.WSL = isWSL(env.Kernel)
	if p.DataDir != "" {
		env.DataDirFS = p.dataDirFS()
	}
	return env
}

// dataDirFS reports the filesystem of the data directory, or of its nearest
// existing parent when it has not been created yet.
func (p *Prober) dataDirFS() string {
	dir := p.DataDir
	for {
		if t, err := p.Statfs(dir); err == nil {
			return fsTypeName(t)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "unknown"
		}
		dir = parent
	}
}

func (p *Prober) wsl() bool {
	rel, _ := os.ReadFile(p.OSReleaseFile)
	return isWSL(string(rel))
}

// ---- namespace probes ----

// runChild clones SelfExe with the given flags (plus CLONE_NEWUSER and the
// rootless mapping) and returns what the child reported.
func (p *Prober) runChild(ctx context.Context, flags uintptr, mode string, args ...string) outcome {
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.SelfExe, append([]string{"probe", mode}, args...)...)
	cmd.Env = append(os.Environ(), ProbeEnv+"=1")
	cmd.SysProcAttr = namespaces.SysProcAttrFlags(flags|syscall.CLONE_NEWUSER, os.Getuid(), os.Getgid())
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := namespaces.Start(cmd); err != nil {
		o := outcome{Message: "clone failed: " + err.Error()}
		var errno syscall.Errno
		if errors.As(err, &errno) {
			o.Errno = int(errno)
		}
		return o
	}
	waitErr := cmd.Wait()
	var o outcome
	if err := json.NewDecoder(&out).Decode(&o); err != nil {
		msg := "probe child produced no result"
		if waitErr != nil {
			msg += ": " + waitErr.Error()
		}
		return outcome{Message: msg}
	}
	return o
}

func fromOutcome(o outcome, okReason string) Result {
	if o.OK {
		return Result{State: Supported, Reason: okReason}
	}
	return Result{State: Unsupported, Reason: o.Message, Errno: o.Errno}
}

func (p *Prober) userNS(ctx context.Context) Result {
	r := fromOutcome(p.runChild(ctx, 0, "noop"), "unprivileged user namespace created with a single-ID mapping")
	if r.State == Supported {
		return r
	}
	if v, ok := namespaces.ReadSysctl(p.SysctlRoot, "user/max_user_namespaces"); ok && v == 0 {
		r.Reason += " (user.max_user_namespaces is 0)"
	}
	if v, ok := namespaces.ReadSysctl(p.SysctlRoot, "kernel/unprivileged_userns_clone"); ok && v == 0 {
		r.Reason += " (kernel.unprivileged_userns_clone is 0)"
	}
	if v, ok := namespaces.ReadSysctl(p.SysctlRoot, "kernel/apparmor_restrict_unprivileged_userns"); ok && v == 1 {
		r.Reason += " (kernel.apparmor_restrict_unprivileged_userns is 1)"
	}
	r.Remediation = "enable user namespaces: check user.max_user_namespaces, kernel.unprivileged_userns_clone (Debian/Ubuntu), " +
		"kernel.apparmor_restrict_unprivileged_userns (Ubuntu 23.10+) and CONFIG_USER_NS; EBI never falls back to running without a user namespace"
	return r
}

// needUserNS short-circuits probes that can only run inside a user namespace.
func (p *Prober) needUserNS(ctx context.Context) (Result, bool) {
	if u := p.eval(ctx, UserNamespace); u.State != Supported {
		return Result{State: Unknown, Reason: "not evaluated: EBI is rootless-only and user_namespace is " + string(u.State)}, false
	}
	return Result{}, true
}

func (p *Prober) nsProbe(ctx context.Context, name string, flag uintptr, mode string) Result {
	if r, ok := p.needUserNS(ctx); !ok {
		return r
	}
	r := fromOutcome(p.runChild(ctx, flag, mode), "namespace created in an unprivileged user namespace")
	if r.State == Unsupported {
		r.Remediation = "the kernel refused " + name + " (CONFIG_" + strings.ToUpper(strings.TrimSuffix(name, "_namespace")) + "_NS?)"
	}
	return r
}

func (p *Prober) procfs(ctx context.Context) Result {
	if r, ok := p.needUserNS(ctx); !ok {
		return r
	}
	r := fromOutcome(p.runChild(ctx, syscall.CLONE_NEWPID|syscall.CLONE_NEWNS, "proc"), "fresh /proc mounted in a user and PID namespace")
	if r.State == Unsupported {
		r.Remediation = "the kernel refuses a fresh /proc mount in a user namespace when the existing /proc has masked or over-mounted paths (running inside another container?) or when capabilities are stripped (AppArmor)"
	}
	return r
}

// ---- overlayfs ----

func (p *Prober) overlay(ctx context.Context) Result {
	if r, ok := p.needUserNS(ctx); !ok {
		return r
	}
	if p.DataDir == "" {
		return Result{State: Unknown, Reason: "no data directory configured"}
	}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return Result{State: Unsupported, Reason: "cannot create data directory: " + err.Error(), Errno: errnoOf(err)}
	}
	tmp, err := os.MkdirTemp(p.DataDir, "probe-")
	if err != nil {
		return Result{State: Unsupported, Reason: "cannot create a probe directory: " + err.Error(), Errno: errnoOf(err)}
	}
	r := fromOutcome(p.runChild(ctx, syscall.CLONE_NEWNS, "overlay", tmp),
		"overlay mounted in a user namespace on "+p.dataDirFS())
	if err := os.RemoveAll(tmp); err != nil {
		r.Reason += " (cleanup of " + tmp + " failed: " + err.Error() + ")"
	}
	if r.State == Unsupported {
		r.Reason += " [data directory filesystem: " + p.dataDirFS() + "]"
		r.Remediation = "overlayfs needs kernel 5.11+ for unprivileged mounts and an upper directory on a filesystem with xattr support; " +
			"keep the data directory on a native Linux filesystem (ext4, xfs, btrfs), not on 9p/drvfs such as /mnt/c"
	}
	return r
}

func errnoOf(err error) int {
	var e syscall.Errno
	if errors.As(err, &e) {
		return int(e)
	}
	return 0
}

// ---- cgroups v2 ----

func (p *Prober) cgroupV2(ctx context.Context) Result {
	t, err := p.Statfs(p.CgroupRoot)
	if err != nil {
		return Result{State: Unsupported, Reason: fmt.Sprintf("cannot stat %s: %v", p.CgroupRoot, err), Errno: errnoOf(err),
			Remediation: p.cgroupFix()}
	}
	if t == cgroup2Magic {
		return Result{State: Supported, Reason: p.CgroupRoot + " is a unified cgroup2 hierarchy"}
	}
	reason := fmt.Sprintf("%s is %s, not cgroup2", p.CgroupRoot, fsTypeName(t))
	if u, err := p.Statfs(filepath.Join(p.CgroupRoot, "unified")); err == nil && u == cgroup2Magic {
		reason += " (hybrid hierarchy: cgroup2 is mounted at " + filepath.Join(p.CgroupRoot, "unified") + " while controllers stay on v1)"
	}
	return Result{State: Unsupported, Reason: reason, Remediation: p.cgroupFix()}
}

func (p *Prober) cgroupFix() string {
	fix := "boot the kernel with cgroup_no_v1=all (and systemd.unified_cgroup_hierarchy=1)"
	if p.wsl() {
		fix = "WSL2: in %UserProfile%\\.wslconfig set under [wsl2]: kernelCommandLine = cgroup_no_v1=all systemd.unified_cgroup_hierarchy=1, then run `wsl --shutdown` and reopen the distro"
	}
	return fix
}

var neededControllers = []string{"cpu", "memory", "pids"}

// parseSelfCgroup returns the cgroup v2 path from /proc/self/cgroup content.
func parseSelfCgroup(data string) (string, bool) {
	for _, line := range strings.Split(data, "\n") {
		if strings.HasPrefix(line, "0::") {
			return strings.TrimPrefix(line, "0::"), true
		}
	}
	return "", false
}

// missingControllers lists needed controllers absent from cgroup.controllers.
func missingControllers(data string) []string {
	have := map[string]bool{}
	for _, c := range strings.Fields(data) {
		have[c] = true
	}
	var missing []string
	for _, c := range neededControllers {
		if !have[c] {
			missing = append(missing, c)
		}
	}
	sort.Strings(missing)
	return missing
}

func (p *Prober) cgroupDelegation(ctx context.Context) Result {
	if v := p.eval(ctx, CgroupV2); v.State != Supported {
		return Result{State: Unknown, Reason: "not evaluated: cgroup_v2 is " + string(v.State)}
	}
	raw, err := os.ReadFile(p.SelfCgroupFile)
	if err != nil {
		return Result{State: Unknown, Reason: "cannot read " + p.SelfCgroupFile + ": " + err.Error()}
	}
	rel, ok := parseSelfCgroup(string(raw))
	if !ok {
		return Result{State: Unknown, Reason: "no cgroup v2 entry in " + p.SelfCgroupFile}
	}
	parent := filepath.Join(p.CgroupRoot, rel)
	child := filepath.Join(parent, fmt.Sprintf("ebi-probe-%d", os.Getpid()))
	fix := "rootless limits need a delegated cgroup subtree: run under a systemd user session with Delegate=cpu memory pids " +
		"(on WSL2 enable systemd with [boot] systemd=true in /etc/wsl.conf), or run as root with --allow-root (elevated privileges)"
	if err := os.Mkdir(child, 0o755); err != nil {
		return Result{State: Unsupported, Errno: errnoOf(err), Remediation: fix,
			Reason: fmt.Sprintf("cannot create a child cgroup under %s: %v", parent, err)}
	}
	defer os.Remove(child) // rmdir removes an empty cgroup
	data, err := os.ReadFile(filepath.Join(child, "cgroup.controllers"))
	if err != nil {
		return Result{State: Unsupported, Errno: errnoOf(err), Remediation: fix,
			Reason: "created a child cgroup but cannot read its cgroup.controllers: " + err.Error()}
	}
	if m := missingControllers(string(data)); len(m) > 0 {
		if avail, err := os.ReadFile(filepath.Join(parent, "cgroup.controllers")); err == nil && len(missingControllers(string(avail))) == 0 &&
			syscall.Access(filepath.Join(parent, "cgroup.subtree_control"), 2) == nil {
			return Result{State: Unknown, Reason: fmt.Sprintf("%s offers %s but does not enable them for child cgroups; `ebi run` enables them by moving itself into a leaf cgroup, which only works if no other process shares %s",
				parent, strings.Join(neededControllers, ", "), parent)}
		}
		return Result{State: Unsupported, Remediation: fix,
			Reason: fmt.Sprintf("child cgroup under %s lacks controllers: %s (has: %s)", parent, strings.Join(m, ", "), strings.TrimSpace(string(data)))}
	}
	return Result{State: Supported, Reason: fmt.Sprintf("can create child cgroups under %s with controllers: %s", parent, strings.TrimSpace(string(data)))}
}

// ---- seccomp, veth ----

const prGetSeccomp = 21

func (p *Prober) seccomp(ctx context.Context) Result {
	mode, _, errno := syscall.Syscall(syscall.SYS_PRCTL, prGetSeccomp, 0, 0)
	if errno != 0 {
		return Result{State: Unsupported, Errno: int(errno), Reason: "prctl(PR_GET_SECCOMP) failed: " + errno.Error(),
			Remediation: "the kernel needs CONFIG_SECCOMP"}
	}
	return Result{State: Supported, Reason: fmt.Sprintf("kernel supports seccomp (current mode %d); filter mode is not probed", mode)}
}

func (p *Prober) veth(ctx context.Context) Result {
	err := network.Probe()
	if err == nil {
		return Result{State: Supported, Reason: "created and removed a veth pair and a bridge in the host network namespace"}
	}
	r := Result{State: Unsupported, Reason: err.Error(), Errno: errnoOf(err)}
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || strings.Contains(err.Error(), "not permitted") {
		r.Remediation = "creating veth pairs and bridges needs CAP_NET_ADMIN in the host network namespace: run with --allow-root " +
			"(elevated privileges). Rootless runs support --network none (isolated, loopback only) with port forwarding"
	} else {
		r.Remediation = "the kernel needs CONFIG_VETH and CONFIG_BRIDGE"
	}
	return r
}
