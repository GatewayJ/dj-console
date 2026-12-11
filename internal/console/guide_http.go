package console

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func (s *server) mountSetting(ctx context.Context, p filesystem.Profile) (jfsclient.Setting, error) {
	f, err := s.runtime.MetadataSetting(ctx, p)
	if err != nil {
		return f, err
	}
	if f.Name != p.Name {
		return f, errors.New("卷名与元数据库中的文件系统不符")
	}
	return f, nil
}

func (s *server) loadGuideVolume(w http.ResponseWriter, r *http.Request) (filesystem.Profile, jfsclient.Setting, bool) {
	p, err := s.lookup(r.PathValue("name"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			problem(w, 404, "卷不存在")
		} else {
			problem(w, 503, "无法读取卷连接")
		}
		return p, jfsclient.Setting{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	f, err := s.mountSetting(ctx, p)
	if err != nil {
		problem(w, 422, err.Error())
	}
	return p, f, err == nil
}

type mountCredential struct{ Token, URL string }

// The browser can inspect a volume without issuing a credential. Keep the
// original API for clients that download the guide and token together.
func (s *server) prepareMount(host string, p filesystem.Profile, f jfsclient.Setting, issue bool) (mountCredential, deployment.MountStorage, int, error) {
	if !strings.HasPrefix(p.MetaURL, "postgres://") {
		return mountCredential{}, deployment.MountStorage{}, 422, errors.New("Token 挂载需要 PostgreSQL 元数据库")
	}
	binding, err := s.createDefaults.MountStorage(f.Storage, f.Bucket, f.Shards)
	if err != nil {
		return mountCredential{}, binding, 422, err
	}
	uri := url.URL{Scheme: "djfs", Host: host, Path: "/" + p.Name}
	c := mountCredential{URL: uri.String()}
	if issue {
		c.Token, err = s.mountToken(p, f.UUID)
		if errors.Is(err, errMountTokenRevoked) {
			return mountCredential{}, binding, http.StatusConflict, err
		}
		if err != nil {
			return mountCredential{}, binding, http.StatusServiceUnavailable, err
		}
	}
	return c, binding, http.StatusOK, nil
}

func (s *server) issueMountToken(w http.ResponseWriter, r *http.Request) {
	p, f, ok := s.loadGuideVolume(w, r)
	if !ok {
		return
	}
	credential, _, status, err := s.prepareMount(r.Host, p, f, true)
	if err != nil {
		problem(w, status, err.Error())
		return
	}
	respond(w, 200, credential)
}

type rpcGuide struct {
	ActiveRPC                                int
	UUID                                     string
	TokenRevoked, TLS                        bool
	STSMode                                  string `json:",omitempty"`
	STSWarning                               string `json:",omitempty"`
	Token                                    string `json:",omitempty"`
	TokenFile                                string `json:",omitempty"`
	ClientMetaURL, ClientStorage             string
	MountAccess                              string
	DirectoryQuota, CanEdit, CanSelectDirect bool
	RPCUnavailable                           string `json:",omitempty"`
	Targets                                  []guideTarget
}

func tokenGuideTargets(p filesystem.Profile, uri, filename string) []guideTarget {
	posixFile := shellValue("./" + filename)
	targets := make([]guideTarget, 0, 3)
	for _, platform := range []struct{ os, label, driver string }{{"linux", "Linux", "FUSE"}, {"darwin", "macOS", "macFUSE"}} {
		cmd := posixMountCommand(platform.os, "juicefs mount", uri, []string{"--token-file " + posixFile}, p)
		targets = append(targets, guideTarget{
			Label:    platform.label,
			Help:     "安装本项目编译的 juicefs 和 " + platform.driver + "，将 Token 文件保存在当前目录。",
			Commands: []guideCommand{{"挂载文件系统", "chmod 600 " + posixFile + " &&\n" + cmd}},
		})
	}
	args := "juicefs.exe mount "
	if p.MountAccess == filesystem.MountReadOnly {
		args += "--read-only "
	}
	return append(targets, guideTarget{
		Label: "Windows", Help: "安装配套的 juicefs.exe 和 WinFsp，将 Token 文件保存在当前目录。",
		Commands: []guideCommand{{"挂载文件系统", args + "--token-file " + powershellValue("./"+filename) + " " + powershellValue(uri) + " 'J:'"}},
	})
}

func (s *server) mountGuide(w http.ResponseWriter, r *http.Request) {
	mode := r.URL.Query().Get("mode")
	if mode != "" && mode != "direct" && mode != "token" {
		problem(w, 400, "挂载指南模式无效")
		return
	}
	p, f, ok := s.loadGuideVolume(w, r)
	if !ok {
		return
	}
	canEdit := s.profiles[p.Name].Name == "" && !p.Independent && !p.ScopedS3
	hasRPCGuide := strings.HasPrefix(p.MetaURL, "postgres://") && deployment.SupportsMountStorage(f.Storage)
	if mode == "token" || (mode == "" && hasRPCGuide) {
		g := rpcGuide{
			UUID: f.UUID, CanEdit: canEdit, CanSelectDirect: true, TLS: r.TLS != nil,
			MountAccess: p.MountAccess, DirectoryQuota: p.DirectoryQuota,
		}
		credential, binding, status, err := s.prepareMount(r.Host, p, f, mode == "")
		if err != nil {
			if status != http.StatusUnprocessableEntity && status != http.StatusConflict {
				problem(w, status, err.Error())
				return
			}
			g.RPCUnavailable = err.Error()
			g.TokenRevoked = errors.Is(err, errMountTokenRevoked)
		} else {
			endpoint, err := s.createDefaults.EndpointFor(binding.Endpoint)
			if err != nil {
				problem(w, http.StatusUnprocessableEntity, err.Error())
				return
			}
			g.STSMode, g.STSWarning = mountSTSConfig(endpoint)
			g.TokenRevoked = s.mountTokenRevoked(p, f.UUID)
			s.mounts.sessions.Range(func(_, value any) bool {
				m := value.(*mountSession)
				if m.setting.Name == p.Name && m.setting.UUID == f.UUID {
					if _, active := m.snapshot(); active {
						g.ActiveRPC++
					}
				}
				return true
			})
			g.Token, g.TokenFile = credential.Token, p.Name+".token"
			g.ClientMetaURL, g.ClientStorage = credential.URL, binding.ClientBucket
			g.Targets = tokenGuideTargets(p, credential.URL, g.TokenFile)
		}
		respond(w, 200, g)
		return
	}
	g := makeGuide(p, f, s.runtime.CLI, s.createDefaults)
	g.CanEdit, g.CanSelectDirect = canEdit, mode == "direct" || hasRPCGuide
	respond(w, 200, g)
}
