package jfsclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	jfs "github.com/juicedata/juicefs/sdk/go"

	"juicefs-console/internal/filesystem"
)

type Runner struct {
	MountWorkerLauncher func(context.Context, []byte) error
	CLI                 string
	self                string
	cacheDir            string
	slots               chan struct{}
}

func NewRunner(cli, self, cacheDir string) *Runner {
	return &Runner{CLI: cli, self: self, cacheDir: cacheDir, slots: make(chan struct{}, 4)}
}

type tail struct {
	buf   []byte
	limit int
}

func (t *tail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= t.limit {
		t.buf = append(t.buf[:0], p[n-t.limit:]...)
	} else {
		drop := len(t.buf) + n - t.limit
		if drop > 0 {
			t.buf = t.buf[drop:]
		}
		t.buf = append(t.buf, p...)
	}
	return n, nil
}
func childEnv(p filesystem.Profile) []string {
	var env []string
	for _, k := range []string{"PATH", "HOME", "TMPDIR", "LANG", "SSL_CERT_FILE", "SSL_CERT_DIR", "SYSTEMROOT", "NO_PROXY", "HTTPS_PROXY", "HTTP_PROXY", "AWS_REGION", "AWS_DEFAULT_REGION"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	ak, sk := "ACCESS_KEY", "SECRET_KEY"
	// An empty S3 credential in the volume format selects the AWS provider chain.
	if p.MountAccess == filesystem.MountReadOnly {
		ak, sk = "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"
	}
	accessKey, secretKey := p.ObjectCredentials()
	for k, v := range map[string]string{"META_PASSWORD": p.MetadataPassword(), ak: accessKey, sk: secretKey} {
		if v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, "JUICEFS_LOGLEVEL=error", "NO_COLOR=1")
}
func (s *Runner) SDK(ctx context.Context, p filesystem.Profile, r Request) (json.RawMessage, error) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.slots }()
	binding := sha256.Sum256([]byte(p.MetaURL))
	r.CacheDir = filepath.Join(s.cacheDir, fmt.Sprintf("%x", binding[:]))
	r.Name = p.Name
	r.MetaURL = p.MetaURL
	in, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, s.self, "sdk-worker")
	cmd.Stdin = bytes.NewReader(in)
	cmd.Env = childEnv(p)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var ex *exec.ExitError
		if errors.As(err, &ex) {
			for _, line := range strings.Split(string(ex.Stderr), "\n") {
				if strings.HasPrefix(line, "CONSOLE_ERROR ") {
					return nil, errors.New(cleanOutput(p, strings.TrimPrefix(line, "CONSOLE_ERROR ")))
				}
			}
		}
		if ex != nil {
			detail := strings.ToLower(string(ex.Stderr))
			for _, reason := range []struct{ source, show string }{{"password authentication failed", "元数据库拒绝了账号或密码"}, {"wrongpass", "Redis 拒绝了账号或密码"}, {"connection refused", "元数据服务拒绝了连接，请检查地址与端口"}, {"no such host", "无法解析元数据服务域名"}, {"not formatted", "元数据库中没有已初始化的 JuiceFS 卷"}, {"certificate", "无法验证 TLS 证书，请检查域名和 CA 配置"}} {
				if strings.Contains(detail, reason.source) {
					return nil, errors.New(reason.show)
				}
			}
		}
		return nil, errors.New("Go SDK 无法连接卷，请检查元数据服务、存储配置和卷名")
	}
	if !json.Valid(out) {
		return nil, errors.New("SDK 返回了无效的数据")
	}
	return out, nil
}

var addressRE = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"']+`)
var ansi = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func cleanOutput(p filesystem.Profile, text string) string {
	text = ansi.ReplaceAllString(text, "")
	for _, secret := range []string{p.Auth.Password, p.Auth.AccessKey, p.Auth.SecretKey, os.Getenv(p.MetaPasswordEnv), os.Getenv(p.AccessKeyEnv), os.Getenv(p.SecretKeyEnv)} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "***")
			text = strings.ReplaceAll(text, url.QueryEscape(secret), "***")
		}
	}
	text = addressRE.ReplaceAllString(text, "[endpoint]")
	lines := []string{}
	for _, l := range strings.Split(text, "\n") {
		lower := strings.ToLower(l)
		if strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "accesskey") || strings.Contains(lower, "token") || strings.Contains(lower, "encryptkey") {
			continue
		}
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// Track CLI errors even when a long run scrolls their text out of the output tail.
// Restore reports individual name conflicts as warnings; unrelated driver warnings
// are informational and do not describe the result of restoring a file.
type commandOutput struct {
	tail
	restore, failed bool
	suffix          []byte
}

func (b *commandOutput) Write(p []byte) (int, error) {
	if !b.failed {
		data := append(b.suffix, p...)
		const conflict = "<WARNING>: restore "
		b.failed = bytes.Contains(data, []byte("<ERROR>:")) || (b.restore && bytes.Contains(data, []byte(conflict)))
		b.suffix = append(b.suffix[:0], data[max(0, len(data)-len(conflict)+1):]...)
	}
	return b.tail.Write(p)
}
func (s *Runner) Command(ctx context.Context, p filesystem.Profile, op string, args ...string) (string, error) {
	return s.command(ctx, p, op, nil, args...)
}
func (s *Runner) command(ctx context.Context, p filesystem.Profile, op string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, s.CLI, args...)
	cmd.Env = append(childEnv(p), extraEnv...)
	buf := &commandOutput{tail: tail{limit: 4096}, restore: op == "restore"}
	cmd.Stdout = buf
	cmd.Stderr = buf
	err := cmd.Run()
	out := cleanOutput(p, string(buf.buf))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s 失败 (%v)\n%s", op, err, out)
	}
	switch op {
	case "destroy", "account-quota", "sync", "objbench", "bench", "mount-info", "path-compact", "fsck", "gc", "restore", "tier-list", "stats", "cache-check", "cache-warm", "cache-evict":
		if buf.failed {
			return "", fmt.Errorf("%s 返回异常，请检查结果\n%s", op, out)
		}
		return out, nil
	}
	return "", nil
}
func (s *Runner) Observation(ctx context.Context, p filesystem.Profile, args ...string) (string, error) {
	sample, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(sample, s.CLI, args...)
	cmd.Env = childEnv(p)
	out := &tail{limit: 48 << 10}
	diag := &tail{limit: 4096}
	cmd.Stdout = out
	cmd.Stderr = diag
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil && sample.Err() == nil {
		return "", fmt.Errorf("JuiceFS 采样失败: %s", cleanOutput(p, string(diag.buf)))
	}
	text := cleanOutput(p, string(out.buf))
	if text == "" {
		return "采样期间没有记录", nil
	}
	return text, nil
}

type VolumeFeatures struct {
	EnableACL, ChangeLog, UserGroupQuota bool
	TrashDays                            int
	Capacity, Inodes                     uint64
	UploadLimit, DownloadLimit           int64
	MinClientVersion, MaxClientVersion   string
}

type Setting struct {
	Name, UUID, Storage, Bucket string
	Shards                      int
	VolumeFeatures
}

type cliStatus struct {
	Setting Setting
	Stat    *jfs.TrashStat
}

func (s *Runner) readVolumeJSON(ctx context.Context, p filesystem.Profile, result any, args ...string) error {
	cmd := exec.CommandContext(ctx, s.CLI, append(args, p.MetaURL)...)
	cmd.Env = childEnv(p)
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || json.Unmarshal(data, result) != nil {
		return errors.New("无法通过 JuiceFS 读取卷配置或统计")
	}
	return nil
}

func (s *Runner) MetadataSetting(ctx context.Context, p filesystem.Profile) (Setting, error) {
	// With no command flags the paired CLI calls meta.Load(false), prints the
	// redacted format and exits without starting a session or loading S3.
	var f Setting
	if err := s.readVolumeJSON(ctx, p, &f, "config"); err != nil {
		return Setting{}, err
	}
	if f.UUID == "" {
		return Setting{}, errors.New("卷配置缺少 UUID")
	}
	return f, nil
}

type TrashStatus struct {
	jfs.TrashStat
	TrashDays int
}

// Status --more counts delayed slices without requiring a writable SDK mount.
func (s *Runner) TrashStatus(ctx context.Context, p filesystem.Profile) (TrashStatus, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return TrashStatus{}, ctx.Err()
	}
	var status cliStatus
	if err := s.readVolumeJSON(ctx, p, &status, "status", "--more"); err != nil {
		return TrashStatus{}, err
	}
	if status.Setting.UUID == "" {
		return TrashStatus{}, errors.New("卷配置缺少 UUID")
	}
	if status.Setting.Name != p.Name {
		return TrashStatus{}, errors.New("配置的卷名与元数据中的卷名不一致")
	}
	if status.Stat == nil {
		return TrashStatus{}, errors.New("JuiceFS 未返回回收站统计")
	}
	return TrashStatus{TrashStat: *status.Stat, TrashDays: status.Setting.TrashDays}, nil
}
