package console

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func (s *server) readBackupSetting(ctx context.Context, id string) (jfsclient.Setting, error) {
	file, err := s.artifact(ctx, id, ".bin", ".json.gz")
	if err != nil {
		return jfsclient.Setting{}, err
	}
	defer os.Remove(file)
	if filepath.Ext(file) == ".bin" {
		dir, err := os.MkdirTemp(s.dir, "recovery-check-")
		if err != nil {
			return jfsclient.Setting{}, err
		}
		defer os.RemoveAll(dir)
		p := filesystem.Profile{MetaURL: "badger://" + filepath.Join(dir, "meta")}
		if _, err = s.loadBackup(ctx, p, id); err != nil {
			return jfsclient.Setting{}, err
		}
		return s.runtime.MetadataSetting(ctx, p)
	}
	f, err := os.Open(file)
	if err != nil {
		return jfsclient.Setting{}, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return jfsclient.Setting{}, err
	}
	defer z.Close()
	// JuiceFS JSON dumps start with the volume setting, before the inode tree.
	dec := json.NewDecoder(z)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return jfsclient.Setting{}, errors.New("备份格式无效")
	}
	if tok, err := dec.Token(); err != nil || tok != "Setting" {
		return jfsclient.Setting{}, errors.New("备份缺少卷设置")
	}
	var cfg jfsclient.Setting
	err = dec.Decode(&cfg)
	return cfg, err
}
func bucketName(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	if path := strings.Trim(u.Path, "/"); path != "" {
		return strings.Split(path, "/")[0]
	}
	return strings.Split(u.Hostname(), ".")[0]
}
func (s *server) recoverVolume(ctx context.Context, p filesystem.Profile, a action) (string, error) {
	if s.backupVolume(a.BackupID) != p.Name {
		return "", errors.New("备份不属于该卷")
	}
	cfg, err := s.readBackupSetting(ctx, a.BackupID)
	if err != nil {
		return "", err
	}
	if cfg.Name != p.Name || cfg.UUID == "" || cfg.Storage != "s3" {
		return "", errors.New("请选择 S3 卷的元数据备份")
	}
	if bucketName(cfg.Bucket) == "" || bucketName(a.Bucket) == "" || bucketName(cfg.Bucket) == bucketName(a.Bucket) {
		return "", errors.New("请选择已复制完整对象数据且桶名不同的 S3 桶")
	}
	dest, _ := url.Parse(a.TargetURL)
	key := filesystem.EndpointID(dest)
	if err = s.reserveRecovery(key); err != nil {
		return "", err
	}
	defer func() { s.mu.Lock(); delete(s.recovering, key); s.mu.Unlock() }()
	target := filesystem.Profile{Name: p.Name, Tenant: p.Tenant, MetaURL: a.TargetURL, Auth: filesystem.Credentials{Password: a.TargetPassword}}
	sum := sha256.Sum256([]byte(key))
	marker := "recovery-" + hex.EncodeToString(sum[:]) + ".json"
	var loaded struct{ Backup, Bucket string }
	err = s.store.ReadJSON(marker, &loaded)
	if errors.Is(err, os.ErrNotExist) {
		if _, err = s.loadBackup(ctx, target, a.BackupID); err != nil {
			return "", err
		}
		loaded.Backup = a.BackupID
		loaded.Bucket = a.Bucket
		if err = s.store.WriteJSON(marker, loaded); err != nil {
			return "", fmt.Errorf("已加载元数据，请保持目标离线: %w", err)
		}
	} else if err != nil || loaded.Backup != a.BackupID || loaded.Bucket != a.Bucket {
		return "", errors.New("目标存在另一项未完成的恢复")
	}
	current, err := s.runtime.MetadataSetting(ctx, target)
	if err != nil || current.Name != cfg.Name || current.UUID != cfg.UUID {
		return "", errors.New("恢复目标未通过卷身份检查，请保持离线")
	}
	if err = s.runtime.ConfigureStorage(ctx, target, jfsclient.StorageUpdate{MetaURL: target.MetaURL, Bucket: a.Bucket, AccessKey: a.AccessKey, SecretKey: a.SecretKey}); err != nil {
		return "", fmt.Errorf("请保持目标离线，修正凭证后用同一备份重试: %w", err)
	}
	current, err = s.runtime.MetadataSetting(ctx, target)
	if err != nil || strings.TrimRight(current.Bucket, "/") != strings.TrimRight(a.Bucket, "/") {
		return "", errors.New("恢复目标未通过存储桶检查，请保持离线")
	}
	if _, err = s.runtime.SDK(ctx, target, jfsclient.Request{Operation: "status"}); err != nil {
		return "", err
	}
	if err = s.store.Delete(ctx, marker); err != nil {
		return "", err
	}
	return "目标卷已通过身份和对象存储配置检查，可使用目标 META-URL 挂载。", nil
}

func (s *server) reserveRecovery(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovering == nil {
		s.recovering = make(map[string]bool)
	}
	if s.recovering[key] {
		return errors.New("目标正在恢复")
	}
	inUse := func(p filesystem.Profile) bool { u, _ := url.Parse(p.MetaURL); return filesystem.EndpointID(u) == key }
	for _, p := range s.profiles {
		if inUse(p) {
			return errors.New("目标元数据服务已经登记")
		}
	}
	for _, c := range s.records.Connections {
		if inUse(c.Profile) {
			return errors.New("目标元数据服务已经登记")
		}
	}
	s.recovering[key] = true
	return nil
}
func (s *server) loadBackup(ctx context.Context, target filesystem.Profile, id string) (string, error) {
	file, err := s.artifact(ctx, id, ".bin", ".json.gz")
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	args := []string{"load"}
	if strings.HasSuffix(file, ".bin") {
		args = append(args, "--binary")
	}
	return s.runtime.Command(ctx, target, "load", append(args, target.MetaURL, file)...)
}
