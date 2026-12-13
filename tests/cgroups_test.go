//go:build linux

package tests

import (
	"ebi/internal/cgroups"
	"encoding/json"
	"strings"
	"testing"
)

func TestLimitFlagsValidated(t *testing.T) {
	needUserNS(t)
	for _, tc := range [][]string{
		{"--memory", "abc"}, {"--memory", "100"}, {"--memory", "-5m"}, {"--cpus", "-1"}, {"--cpus", "0.001"}, {"--pids-limit", "-1"},
	} {
		_, errOut, code := run(tc, "true")
		if code != 125 || errOut == "" {
			t.Errorf("%v: code=%d err=%q", tc, code, errOut)
		}
	}
}

// limitsAvailable reports whether this environment can apply cgroup limits to
// a run, and the reason when it cannot.
func limitsAvailable(t *testing.T) (bool, string) {
	needUserNS(t)
	_, errOut, code := run([]string{"--data-dir", dataDir(t), "--memory", "64m", "--cpus", "1", "--pids-limit", "100"}, "true")
	return code == 0, errOut
}

// Wherever limits cannot be applied, asking for them must fail loudly.
func TestLimitsAreNeverSilentlyIgnored(t *testing.T) {
	ok, why := limitsAvailable(t)
	if ok {
		t.Skip("limits work here; enforcement is covered by the tests below")
	}
	_, errOut, code := run([]string{"--data-dir", dataDir(t), "--memory", "64m"}, "true")
	if code != 125 {
		t.Fatalf("unsupported limits must stop the run (exit 125), got %d", code)
	}
	if !strings.Contains(errOut, "cgroup") || !strings.Contains(errOut, "fix:") && !strings.Contains(errOut, "Delegate") {
		t.Fatalf("the error must name cgroups and how to fix it: %q", errOut)
	}
	t.Logf("limits unavailable here (reported, not skipped): %s", strings.SplitN(strings.TrimSpace(why), "\n", 2)[0])
}

func statsFrom(t *testing.T, errOut string) cgroups.Stats {
	t.Helper()
	for _, l := range strings.Split(errOut, "\n") {
		if rest, ok := strings.CutPrefix(l, "ebi: stats: "); ok {
			var s cgroups.Stats
			if err := json.Unmarshal([]byte(rest), &s); err != nil {
				t.Fatalf("bad stats line %q: %v", l, err)
			}
			return s
		}
	}
	t.Fatalf("no stats line in %q", errOut)
	return cgroups.Stats{}
}

func needLimits(t *testing.T) {
	t.Helper()
	if ok, why := limitsAvailable(t); !ok {
		t.Skip("cgroup v2 limits unavailable: " + strings.SplitN(strings.TrimSpace(why), "\n", 2)[0])
	}
}

func TestMemoryLimitKillsHog(t *testing.T) {
	needLimits(t)
	out, errOut, code := run([]string{"--data-dir", dataDir(t), "--memory", "32m", "--stats"}, "sh", "-c", `x=$(head -c 300000000 /dev/zero | tr '\0' a); echo survived`)
	s := statsFrom(t, errOut)
	if code != 137 || strings.Contains(out, "survived") || s.OOMKills < 1 || !strings.Contains(errOut, "memory limit") {
		t.Fatalf("code=%d out=%q oom=%d err=%q", code, out, s.OOMKills, errOut)
	}
	if s.MemoryPeakBytes > 0 && s.MemoryPeakBytes > 48<<20 {
		t.Errorf("peak %d exceeds the limit by too much", s.MemoryPeakBytes)
	}
}

func TestPidsLimitStopsForkBomb(t *testing.T) {
	needLimits(t)
	_, errOut, code := run([]string{"--data-dir", dataDir(t), "--pids-limit", "6"}, "sh", "-c", `for i in 1 2 3 4 5 6 7 8 9 10 11 12; do sleep 2 & done; wait`)
	low := strings.ToLower(errOut)
	if !strings.Contains(low, "fork") && !strings.Contains(low, "resource temporarily unavailable") {
		t.Fatalf("process limit not enforced (code %d): %q", code, errOut)
	}
}

func TestCPULimitThrottles(t *testing.T) {
	needLimits(t)
	_, errOut, code := run([]string{"--data-dir", dataDir(t), "--cpus", "0.2", "--stats"}, "sh", "-c", `end=$(( $(date +%s) + 2 )); while [ $(date +%s) -lt $end ]; do :; done`)
	s := statsFrom(t, errOut)
	if code != 0 || s.CPUThrottledPeriods == 0 || s.CPUUsageUsec > 1_200_000 {
		t.Fatalf("code=%d usage=%dus throttled periods=%d", code, s.CPUUsageUsec, s.CPUThrottledPeriods)
	}
}

func TestStatsWithoutLimits(t *testing.T) {
	needLimits(t)
	_, errOut, code := run([]string{"--data-dir", dataDir(t), "--stats"}, "true")
	s := statsFrom(t, errOut)
	if code != 0 || len(s.Unavailable) == 5 {
		t.Fatalf("code=%d stats=%+v", code, s)
	}
}
