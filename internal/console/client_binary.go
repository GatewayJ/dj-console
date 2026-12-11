package console

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// The fixed CLI path may also point to a wrapper containing deployment
// secrets. Only distribute a real JuiceFS Go executable.
type clientArtifact struct {
	OS, Arch, Filename, Version, SHA256 string
	Size                                int64
}

func (s *server) openClientBinary(w http.ResponseWriter) (*os.File, clientArtifact) {
	var out clientArtifact
	if s.runtime != nil {
		f, err := os.Open(s.runtime.CLI)
		if err == nil {
			if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() {
				if build, err := buildinfo.Read(f); err == nil && build.Path == "github.com/juicedata/juicefs" {
					for _, setting := range build.Settings {
						switch setting.Key {
						case "GOOS":
							out.OS = setting.Value
						case "GOARCH":
							out.Arch = setting.Value
						}
					}
					if out.OS != "" && out.Arch != "" {
						out.Size = fi.Size()
						out.Filename = "juicefs"
						if out.OS == "windows" {
							out.Filename += ".exe"
						}
						return f, out
					}
				}
			}
			f.Close()
		}
	}
	problem(w, http.StatusNotFound, "未找到可供下载的 JuiceFS 可执行文件")
	return nil, out
}

func (s *server) clientBinaryInfo(w http.ResponseWriter, r *http.Request) {
	f, info := s.openClientBinary(w)
	if f == nil {
		return
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil || n != info.Size {
		problem(w, 503, "客户端文件读取失败")
		return
	}
	info.SHA256 = fmt.Sprintf("%x", hash.Sum(nil))
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if data, err := exec.CommandContext(ctx, s.runtime.CLI, "version").Output(); err == nil {
		if text, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "juicefs version "); ok && len(text) < 100 && !strings.ContainsAny(text, "\n\r") {
			info.Version = text
		}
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
