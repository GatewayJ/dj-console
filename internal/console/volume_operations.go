package console

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func (s *server) execute(ctx context.Context, p filesystem.Profile, id string, a action) (string, error) {
	if a.Op == "destroy" {
		return "", s.destroyVolume(ctx, p, a.UUID, a.cleanupOnly)
	}
	if a.Op == "format" {
		if err := s.formatVolume(ctx, p); err != nil {
			return "", err
		}
	}
	// Interactive mounts and externally accessible services use the issued mount identity.
	switch a.Op {
	case "format", "service-start", "service-stop", "server-mount", "server-umount", "debug", "profile", "stats", "bench", "mount-info", "path-compact", "cache-check", "cache-warm", "cache-evict":
	default:
		var err error
		p, err = s.ownerProfile(p)
		if err != nil {
			return "", err
		}
	}
	// An offline restore drill uses only the saved metadata.
	if a.Op != "verify-backup" && a.Op != "recover" && a.Op != "service-stop" {
		if _, e := s.runtime.SDK(ctx, p, jfsclient.Request{Operation: "status"}); e != nil {
			return "", e
		}
	}
	if jfsclient.IsFileChange(a.Op) {
		_, err := s.runtime.SDK(ctx, p, jfsclient.Request{Operation: a.Op, Path: a.Path, Options: a.Options})
		return "", err
	}
	switch a.Op {
	case "format":
		return "卷已初始化并通过名称检查", nil
	case "rename", "clone", "remove", "quota-repair", "mkdir", "quota-set", "quota-delete", "quota-check", "chmod", "chown", "acl-set":
		req := jfsclient.Request{Options: a.Options, Destination: a.Destination, Operation: a.Op, Path: a.Path, Mode: a.Mode, Kind: a.Kind, Rule: a.Rule, Capacity: value(a.Capacity) << 30, Inodes: value(a.Inodes)}
		if a.Op == "chown" {
			req.UID = *a.UID
			req.GID = *a.GID
		}
		b, e := s.runtime.SDK(ctx, p, req)
		if string(b) == "null" {
			return "", e
		}
		return string(b), e
	case "settings":
		args := []string{"config", "--yes"}
		if a.MinVersion != "" {
			args = append(args, "--min-client-version", a.MinVersion)
		}
		if a.MaxVersion != "" {
			args = append(args, "--max-client-version", a.MaxVersion)
		}
		for _, kv := range []struct {
			k string
			v *uint64
		}{{"--capacity", a.Capacity}, {"--inodes", a.Inodes}, {"--trash-days", a.TrashDays}, {"--upload-limit", a.UploadLimit}, {"--download-limit", a.DownloadLimit}} {
			if kv.v != nil {
				args = append(args, kv.k, strconv.FormatUint(*kv.v, 10))
			}
		}
		return s.runtime.Command(ctx, p, a.Op, append(args, p.MetaURL)...)
	case "backup":
		ext := ".json.gz"
		if a.BackupFormat == "binary" {
			ext = ".bin"
		}
		temp := filepath.Join(s.dir, id+ext)
		args := []string{"dump"}
		if a.BackupFormat == "binary" {
			args = append(args, "--binary")
		}
		if a.SkipTrash {
			args = append(args, "--skip-trash")
		}
		if a.Path != "" && a.Path != "/" {
			args = append(args, "--subdir", a.Path)
		}
		args = append(args, p.MetaURL, temp)
		if _, e := s.runtime.Command(ctx, p, a.Op, args...); e != nil {
			os.Remove(temp)
			return "", e
		}
		return "元数据备份可下载", nil
	case "restore":
		return s.runtime.Command(ctx, p, a.Op, "restore", "--put-back", p.MetaURL, a.Hour)
	case "verify-backup":
		if s.completedJobVolume(a.BackupID, "backup") != p.Name {
			return "", errors.New("当前卷没有这份备份")
		}
		tmp, e := os.MkdirTemp(s.dir, "verify-backup-")
		if e != nil {
			return "", e
		}
		defer os.RemoveAll(tmp)
		target := filesystem.Profile{Name: p.Name, MetaURL: "badger://" + filepath.Join(tmp, "meta")}
		if _, e = s.loadBackup(ctx, target, a.BackupID); e != nil {
			return "", e
		}
		if _, e = s.runtime.Command(ctx, target, "verify", "status", target.MetaURL); e != nil {
			return "", e
		}
		return "元数据已导入临时 Badger 元数据目录并通过状态检查", nil
	case "enable-acl":
		return s.runtime.Command(ctx, p, "config", "config", "--enable-acl", "--yes", p.MetaURL)
	case "gc-delete":
		return s.runtime.Command(ctx, p, "gc", "gc", "--delete", p.MetaURL)
	case "compact":
		return s.runtime.Command(ctx, p, "gc", "gc", "--compact", p.MetaURL)
	case "repair":
		return s.runtime.Command(ctx, p, "fsck", "fsck", "--recursive", "--repair", "--path", a.Path, p.MetaURL)
	case "fsck", "gc":
		return s.runtime.Command(ctx, p, a.Op, a.Op, p.MetaURL)
	}
	return s.manageVolume(ctx, p, id, a)
}
