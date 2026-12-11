package deployment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MountStateDir is shared with the optional external worker launcher. Only the
// caller's Unix account may create, replace or connect to its worker sockets.
func MountStateDir(requested, configPath string) (string, error) {
	if requested == "" {
		config, err := filepath.Abs(configPath)
		if err != nil {
			return "", err
		}
		hash := sha256.Sum256([]byte(config))
		requested = filepath.Join(os.TempDir(), fmt.Sprintf("djfs-%d-%x", os.Geteuid(), hash[:8]))
	}
	dir, err := filepath.Abs(requested)
	if err != nil {
		return "", err
	}
	if len(filepath.Join(dir, "m-"+strings.Repeat("x", 26))) >= len(syscall.RawSockaddrUnix{}.Path) {
		return "", errors.New("mount-state-dir 路径超过 Unix socket 长度限制")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || fi.Mode().Perm() != 0700 || !ok || int(st.Uid) != os.Geteuid() {
		return "", errors.New("mount-state-dir 需要归当前用户所有并具有 0700 权限")
	}
	return dir, nil
}
