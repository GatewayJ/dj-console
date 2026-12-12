//go:build linux || darwin

package console

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestClientArtifactCacheReplacement(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "djfs")
	probes := filepath.Join(dir, "probes")
	t.Setenv("DJFS_CACHE_PROBES", probes)
	install := func(version string) string {
		t.Helper()
		script := "#!/bin/sh\nprintf 'probe\\n' >> \"$DJFS_CACHE_PROBES\"\nprintf 'djfs version " + version + "\\n'\n"
		tmp := filepath.Join(dir, "new")
		if err := os.WriteFile(tmp, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, name); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
	}
	open := func() *os.File {
		t.Helper()
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	firstDigest := install("v1")
	first := open()
	defer first.Close()
	secondDigest := install("v2")
	var cache clientArtifactCache
	inspect := func(f *os.File) (clientArtifact, error) {
		fi, err := f.Stat()
		if err != nil {
			return clientArtifact{}, err
		}
		return cache.inspect(context.Background(), f, clientArtifact{Size: fi.Size()})
	}
	old, err := inspect(first)
	if err != nil || old.Version != "v1" || old.SHA256 != firstDigest {
		t.Fatalf("open executable changed across rename: %+v, %v", old, err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		f := open()
		wg.Go(func() {
			defer f.Close()
			current, err := inspect(f)
			if err != nil || current.Version != "v2" || current.SHA256 != secondDigest {
				t.Errorf("current executable: %+v, %v", current, err)
			}
		})
	}
	wg.Wait()
	count, err := os.ReadFile(probes)
	if err != nil || strings.Count(string(count), "probe\n") != 2 {
		t.Fatalf("expected one inspection per executable, got %q: %v", count, err)
	}
}
