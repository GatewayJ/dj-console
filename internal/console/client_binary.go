package console

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// The fixed CLI path may also point to a wrapper containing deployment
// secrets. Only distribute the executable built from the paired CLI entry point.
type clientArtifact struct {
	OS, Arch, Filename, Version, SHA256 string
	Size                                int64
}

func identifyClientBinary(build *debug.BuildInfo, size int64) (clientArtifact, bool) {
	if build.Path != "github.com/juicedata/juicefs/cmd/djfs" {
		return clientArtifact{}, false
	}
	info := clientArtifact{Filename: "djfs", Size: size}
	for _, setting := range build.Settings {
		switch setting.Key {
		case "GOOS":
			info.OS = setting.Value
		case "GOARCH":
			info.Arch = setting.Value
		}
	}
	if info.OS == "windows" {
		info.Filename += ".exe"
	}
	return info, info.OS != "" && info.Arch != ""
}

func (s *server) openClientBinary(w http.ResponseWriter) (*os.File, clientArtifact) {
	if s.runtime != nil {
		f, err := os.Open(s.runtime.CLI)
		if err == nil {
			if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() {
				if build, err := buildinfo.Read(f); err == nil {
					if info, ok := identifyClientBinary(build, fi.Size()); ok {
						return f, info
					}
				}
			}
			f.Close()
		}
	}
	problem(w, http.StatusNotFound, "未找到可供下载的 djfs 可执行文件")
	return nil, clientArtifact{}
}

type clientArtifactCache struct {
	mu   sync.Mutex
	file os.FileInfo
	info clientArtifact
}

func sameArtifact(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Run version against the verified open file even if an upgrade replaces its path.
func artifactVersion(ctx context.Context, f *os.File, size int64) string {
	var cmd *exec.Cmd
	if runtime.GOOS == "linux" {
		cmd = exec.CommandContext(ctx, "/proc/self/fd/3", "version")
		cmd.ExtraFiles = []*os.File{f}
	} else {
		dir, err := os.MkdirTemp("", "djfs-version-")
		if err != nil {
			return ""
		}
		defer os.RemoveAll(dir)
		name := filepath.Join(dir, filepath.Base(f.Name()))
		// A private hard link preserves the executable's identity on the same filesystem.
		// A verified copy also works when the temporary directory is on another volume.
		original, err := f.Stat()
		if err != nil {
			return ""
		}
		if err = os.Link(f.Name(), name); err != nil || !sameRegularLink(name, original) {
			os.Remove(name)
			out, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
			if err != nil {
				return ""
			}
			n, copyErr := io.Copy(out, io.NewSectionReader(f, 0, size))
			closeErr := out.Close()
			if copyErr != nil || closeErr != nil || n != size {
				return ""
			}
		}
		cmd = exec.CommandContext(ctx, name, "version")
	}
	data, err := cmd.Output()
	text, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "djfs version ")
	if err != nil || !ok || len(text) >= 100 || strings.ContainsAny(text, "\n\r") {
		return ""
	}
	return text
}

func sameRegularLink(name string, original os.FileInfo) bool {
	link, err := os.Lstat(name)
	return err == nil && link.Mode().IsRegular() && os.SameFile(original, link)
}

func (c *clientArtifactCache) inspect(ctx context.Context, f *os.File, info clientArtifact) (clientArtifact, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return clientArtifact{}, err
	}
	fi, err := f.Stat()
	if err != nil {
		return clientArtifact{}, err
	}
	if sameArtifact(c.file, fi) {
		return c.info, nil
	}
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil || size != fi.Size() || size != info.Size {
		return clientArtifact{}, errors.New("client binary size changed or read failed")
	}
	info.SHA256 = fmt.Sprintf("%x", hash.Sum(nil))
	versionCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	info.Version = artifactVersion(versionCtx, f, size)
	after, err := f.Stat()
	if err != nil || !sameArtifact(fi, after) {
		return clientArtifact{}, errors.New("client binary changed while inspecting it")
	}
	if info.Version != "" {
		c.file, c.info = fi, info
	}
	return info, nil
}

func (s *server) clientBinaryInfo(w http.ResponseWriter, r *http.Request) {
	f, info := s.openClientBinary(w)
	if f == nil {
		return
	}
	defer f.Close()
	info, err := s.artifacts.inspect(r.Context(), f, info)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "客户端文件读取失败")
		return
	}
	respond(w, 200, info)
}

func (s *server) clientBinary(w http.ResponseWriter, r *http.Request) {
	f, info := s.openClientBinary(w)
	if f == nil {
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", "attachment; filename="+info.Filename)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, info.Filename, time.Time{}, f)
}
