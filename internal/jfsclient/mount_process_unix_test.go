//go:build unix

package jfsclient

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestMountWorkerSurvivesLauncherProcessGroup(t *testing.T) {
	const helperDir = "DJFS_TEST_LAUNCHER_DIR"
	if dir := os.Getenv(helperDir); dir != "" {
		if _, err := startMetadataServer(dir, filepath.Join(dir, "cli"), DefaultPoolLimit, true); err != nil {
			t.Fatal(err)
		}
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	dir, err := os.MkdirTemp("", "djfs-group-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	script := "#!/bin/sh\ndir=${0%/*}\ni=0\nwhile [ \"$i\" -lt 100 ]; do\n  if [ -e \"$dir/probe\" ]; then : > \"$dir/continued\"; exit 0; fi\n  sleep 0.05\n  i=$((i+1))\ndone\n"
	if err := os.WriteFile(filepath.Join(dir, "cli"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestMountWorkerSurvivesLauncherProcessGroup$")
	cmd.Env = append(os.Environ(), helperDir+"="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatal("launcher did not start worker", err)
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		if _, err := os.Stat(filepath.Join(dir, "continued")); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("worker exited with the launcher's process group")
}
