//go:build linux

package filesystem

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateRootfs(t *testing.T) {
	data := t.TempDir()
	good := t.TempDir()
	file := filepath.Join(t.TempDir(), "f")
	os.WriteFile(file, nil, 0o644)
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(good, link)
	inData := filepath.Join(data, "containers")
	os.MkdirAll(inData, 0o755)
	comma := filepath.Join(t.TempDir(), "a,b")
	os.Mkdir(comma, 0o755)

	cases := []struct {
		name, path, wantErr string
	}{
		{"ok", good, ""},
		{"symlink resolves", link, ""},
		{"empty", "", "empty"},
		{"host root", "/", "host root"},
		{"missing", filepath.Join(good, "nope"), "nope"},
		{"not a dir", file, "not a directory"},
		{"inside data dir", inData, "overlap"},
		{"is the data dir", data, "overlap"},
		{"contains the data dir", filepath.Dir(data), "overlap"},
		{"overlayfs-unsafe char", comma, "overlayfs options"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ValidateRootfs(data, c.path)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected: %v", err)
				}
				real, _ := filepath.EvalSymlinks(good)
				if got != real {
					t.Fatalf("got %q, want resolved %q", got, real)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want error containing %q, got %v", c.wantErr, err)
			}
		})
	}
}

func TestValidateDataDir(t *testing.T) {
	d, err := ValidateDataDir(filepath.Join(t.TempDir(), "new", "dir"))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(d); err != nil || !st.IsDir() {
		t.Fatal("data dir must be created")
	}
	if _, err := ValidateDataDir(filepath.Join(t.TempDir(), "a:b")); err == nil {
		t.Fatal("':' must be rejected")
	}
}

func TestCreateRemoveAndLiveness(t *testing.T) {
	data := t.TempDir()
	l, lock, err := Create(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{l.Upper, l.Work, l.Merged} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Fatalf("%s missing", d)
		}
	}
	if !IsLive(data, l.ID) {
		t.Fatal("a held lock must read as live")
	}
	if removed, _ := Prune(data); len(removed) != 0 {
		t.Fatalf("Prune removed a live container: %v", removed)
	}
	if err := l.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Dir); !os.IsNotExist(err) {
		t.Fatal("directory must be gone")
	}
	if IsLive(data, l.ID) {
		t.Fatal("removed container is not live")
	}
}

func TestPruneRemovesStaleOnly(t *testing.T) {
	data := t.TempDir()
	live, lock, _ := Create(data)
	defer live.Remove(lock)

	// Stale: lock file exists but nobody holds it (the owner was killed).
	stale := NewLayout(data, "deadbeef0001")
	os.MkdirAll(stale.Upper, 0o700)
	os.WriteFile(stale.LockFile, nil, 0o600)
	os.WriteFile(filepath.Join(stale.Upper, "f"), []byte("x"), 0o600)

	// Fresh directory without a lock yet: a creator may still be starting.
	young := NewLayout(data, "deadbeef0002")
	os.MkdirAll(young.Dir, 0o700)
	// Old directory without a lock: the creator died before locking.
	old := NewLayout(data, "deadbeef0003")
	os.MkdirAll(old.Dir, 0o700)
	past := time.Now().Add(-time.Hour)
	os.Chtimes(old.Dir, past, past)

	removed, err := Prune(data)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(removed, ",")
	if !strings.Contains(got, "deadbeef0001") || !strings.Contains(got, "deadbeef0003") || strings.Contains(got, "deadbeef0002") || strings.Contains(got, live.ID) {
		t.Fatalf("removed %v", removed)
	}
	if _, err := os.Stat(young.Dir); err != nil {
		t.Fatal("young lock-less directory must survive")
	}
	if _, err := os.Stat(live.Dir); err != nil {
		t.Fatal("live container must survive")
	}
}

// The workload may create directories it cannot later enter or write.
func TestRemoveAllHandlesUnwritableDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "upper")
	hard := filepath.Join(root, "a", "b")
	os.MkdirAll(hard, 0o755)
	os.WriteFile(filepath.Join(hard, "f"), nil, 0o644)
	os.Chmod(hard, 0o555)
	os.Chmod(filepath.Join(root, "a"), 0o000)
	if err := removeAll(root); err != nil {
		t.Fatalf("removeAll: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("tree must be gone")
	}
}

func TestLayoutAtMatchesNewLayout(t *testing.T) {
	a := NewLayout("/d", "abc")
	b := LayoutAt(a.Dir)
	if a != b {
		t.Fatalf("%+v != %+v", a, b)
	}
}
