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

func (s *server) credentialForMount(host string, p filesystem.Profile, f jfsclient.Setting) (mountCredential, deployment.MountStorage, int, error) {
	if !strings.HasPrefix(p.MetaURL, "postgres://") {
		return mountCredential{}, deployment.MountStorage{}, 422, errors.New("Token 挂载需要 PostgreSQL 元数据库")
	}
	binding, err := s.createDefaults.MountStorage(f.Storage, f.Bucket, f.Shards)
	if err != nil {
		return mountCredential{}, binding, 422, err
	}
	token, err := s.mountToken(p, f.UUID)
	if err != nil {
		return mountCredential{}, binding, 503, err
	}
	uri := url.URL{Scheme: "djfs", Host: host, Path: "/" + p.Name}
	return mountCredential{token, uri.String()}, binding, 200, nil
}

func (s *server) issueMountToken(w http.ResponseWriter, r *http.Request) {
	p, f, ok := s.loadGuideVolume(w, r)
	if !ok {
		return
	}
	credential, _, status, err := s.credentialForMount(r.Host, p, f)
	if err != nil {
		problem(w, status, err.Error())
		return
	}
	respond(w, 200, credential)
}

type rpcGuide struct {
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
	if mode != "" && mode != "direct" {
		problem(w, 400, "挂载指南模式无效")
		return
	}
	p, f, ok := s.loadGuideVolume(w, r)
	if !ok {
		return
	}
	canEdit := s.profiles[p.Name].Name == "" && !p.Independent && !p.ScopedS3
	hasRPCGuide := strings.HasPrefix(p.MetaURL, "postgres://") && deployment.SupportsMountStorage(f.Storage)
	if mode != "direct" && hasRPCGuide {
		g := rpcGuide{CanEdit: canEdit, CanSelectDirect: true, MountAccess: p.MountAccess, DirectoryQuota: p.DirectoryQuota}
		credential, binding, status, err := s.credentialForMount(r.Host, p, f)
		if err != nil {
			if status != 422 {
				problem(w, status, err.Error())
				return
			}
			g.RPCUnavailable = err.Error()
		} else {
			g.Token, g.TokenFile = credential.Token, p.Name+".token"
			g.ClientMetaURL, g.ClientStorage = credential.URL, binding.ClientBucket
			g.Targets = tokenGuideTargets(p, credential.URL, g.TokenFile)
		}
		respond(w, 200, g)
		return
	}
	g := makeGuide(p, f, s.runtime.CLI, s.createDefaults)
	g.CanEdit, g.CanSelectDirect = canEdit, hasRPCGuide
	respond(w, 200, g)
}
