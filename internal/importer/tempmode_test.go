package importer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCreateTempUmaskCreatesUniqueFiles(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		f, err := createTempUmask(dir, ".metadata.opf-")
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		if !strings.HasPrefix(filepath.Base(f.Name()), ".metadata.opf-") || seen[f.Name()] {
			t.Fatalf("bad or repeated name %q", f.Name())
		}
		seen[f.Name()] = true
	}
}

func TestCreateTempModeRetriesOnCollision(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p-taken"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := []string{"taken", "taken", "free"}
	i := 0
	f, err := createTempMode(dir, "p-", func() (string, error) { n := names[i]; i++; return n, nil }, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if filepath.Base(f.Name()) != "p-free" || i != 3 {
		t.Errorf("name %q after %d draws, want p-free after 3", f.Name(), i)
	}
	// The pre-existing file must be untouched.
	if b, _ := os.ReadFile(filepath.Join(dir, "p-taken")); string(b) != "x" {
		t.Errorf("existing file was modified: %q", b)
	}
}

func TestCreateTempModeExhaustsAttempts(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p-same"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := createTempMode(dir, "p-", func() (string, error) { return "same", nil }, 3)
	if err == nil || f != nil || !strings.Contains(err.Error(), "no free temp name") {
		t.Fatalf("got %v, %v; want exhaustion error", f, err)
	}
}

func TestCreateTempModeSuffixError(t *testing.T) {
	boom := errors.New("rng down")
	if _, err := createTempMode(t.TempDir(), "p-", func() (string, error) { return "", boom }, 3); !errors.Is(err, boom) {
		t.Fatalf("got %v, want %v", err, boom)
	}
}

func TestCreateTempModeOpenError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	calls := 0
	_, err := createTempMode(missing, "p-", func() (string, error) { calls++; return "a", nil }, 3)
	if !errors.Is(err, os.ErrNotExist) || calls != 1 {
		t.Fatalf("got %v after %d draws; want ErrNotExist after 1 (no retry)", err, calls)
	}
}

func TestRandomSuffix(t *testing.T) {
	a, err := randomSuffix()
	if err != nil || len(a) != 16 {
		t.Fatalf("got %q, %v", a, err)
	}
}

// Concurrent callers in one directory must each get their own file; run with -race.
func TestCreateTempUmaskConcurrent(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := createTempUmask(dir, "c-")
			if err != nil {
				t.Error(err)
				return
			}
			f.Close()
			mu.Lock()
			defer mu.Unlock()
			if seen[f.Name()] {
				t.Errorf("duplicate %s", f.Name())
			}
			seen[f.Name()] = true
		}()
	}
	wg.Wait()
}
