package console

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func (s *server) manageVolume(ctx context.Context, p filesystem.Profile, id string, a action) (string, error) {
	switch a.Op {
	case "destroy":
		return s.runtime.Command(ctx, p, a.Op, "destroy", "--yes", p.MetaURL, a.UUID)
	case "rotate-storage":
		return "", s.runtime.ConfigureStorage(ctx, p, jfsclient.StorageUpdate{MetaURL: p.MetaURL, AccessKey: a.AccessKey, SecretKey: a.SecretKey})
	case "tier-config":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--tier", strconv.FormatUint(*a.Tier, 10), "--storage-class", a.Kind, p.MetaURL)
	case "tier-list":
		return s.runtime.Command(ctx, p, a.Op, "tier", "list", p.MetaURL)
	case "tier-set":
		return s.runtime.Command(ctx, p, a.Op, "tier", "set", "--tier", strconv.FormatUint(*a.Tier, 10), p.MetaURL, a.Path)
	case "tier-restore":
		return s.runtime.Command(ctx, p, a.Op, "tier", "restore", p.MetaURL, a.Path)
	case "disable-trash":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--trash-days", "0", p.MetaURL)
	case "enable-trash":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--trash-days", strconv.FormatUint(*a.TrashDays, 10), p.MetaURL)
	case "disable-changelog":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--changelog=false", p.MetaURL)
	case "disable-account-quota":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--user-group-quota=false", p.MetaURL)
	case "enable-changelog":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--changelog", p.MetaURL)
	case "changelog":
		return s.runtime.Observation(ctx, p, "changelog", "--from", strconv.FormatUint(a.From, 10), p.MetaURL)
	case "recover":
		return s.recoverVolume(ctx, p, a)
	case "enable-account-quota":
		return s.runtime.Command(ctx, p, a.Op, "config", "--yes", "--user-group-quota", p.MetaURL)
	case "account-quota":
		sub := a.Kind
		if sub == "repair" {
			sub = "check"
		}
		args := []string{"quota", sub, p.MetaURL}
		if a.Kind != "list" && a.Kind != "repair" {
			if a.UID != nil {
				args = append(args, "--uid", strconv.FormatUint(uint64(*a.UID), 10))
			} else {
				args = append(args, "--gid", strconv.FormatUint(uint64(*a.GID), 10))
			}
		}
		if a.Kind == "repair" {
			args = append(args, "--repair")
		}
		if a.Kind == "set" {
			if a.Capacity != nil {
				args = append(args, "--capacity", strconv.FormatUint(*a.Capacity, 10))
			}
			if a.Inodes != nil {
				args = append(args, "--inodes", strconv.FormatUint(*a.Inodes, 10))
			}
		}
		return s.runtime.Command(ctx, p, a.Op, args...)
	case "sync":
		dest := p
		if a.TargetVolume != "" && a.TargetVolume != p.Name {
			var err error
			dest, err = s.lookup(a.TargetVolume)
			if err == nil {
				dest, err = s.ownerProfile(dest)
			}
			if err != nil {
				return "", err
			}
		}
		return s.runtime.Sync(ctx, p, dest, a.Path, a.Destination)
	case "objbench":
		storage, target := "jfs", p.MetaURL
		if a.Kind == "s3" {
			storage, target = "s3", p.Bucket
		}
		return s.runtime.Command(ctx, p, a.Op, "objbench", "--storage", storage, "--big-object-size", "4M", "--block-size", "1M", "--small-object-size", "16K", "--small-objects", "10", "--threads", "2", "--skip-functional-tests", target)
	case "service-start":
		return "", s.services.Start(ctx, s.ctx, s.runtime, p, a.Kind, s.dir)
	case "service-stop":
		return "", s.services.Stop(ctx, p.Name, a.Kind)
	case "server-mount":
		if !filepath.IsAbs(p.LocalMount) || filepath.Clean(p.LocalMount) != p.LocalMount {
			return "", errors.New("挂载点需要使用绝对路径")
		}
		resolved, err := filepath.EvalSymlinks(p.LocalMount)
		if err != nil || resolved != p.LocalMount {
			return "", errors.New("请准备实际的空挂载目录")
		}
		entries, err := os.ReadDir(resolved)
		if err != nil || len(entries) > 0 {
			return "", errors.New("挂载点必须是现有空目录")
		}
		args := []string{"mount", "-d"}
		if p.MountAccess == filesystem.MountReadOnly {
			args = append(args, "--read-only")
		}
		return s.runtime.Command(ctx, p, a.Op, append(args, p.MetaURL, resolved)...)
	case "bench", "mount-info", "path-compact", "server-umount", "stats", "profile", "debug", "cache-check", "cache-warm", "cache-evict":
		return s.clientDiagnostic(ctx, p, id, a)
	}
	return "", errors.New("未知操作")
}

func (s *server) clientDiagnostic(ctx context.Context, p filesystem.Profile, id string, a action) (string, error) {
	host, err := os.Hostname()
	if err != nil {
		return "", err
	}
	raw, err := s.runtime.SDK(ctx, p, jfsclient.Request{Operation: "session", SID: a.SID})
	if err != nil {
		return "", err
	}
	var client struct {
		HostName, MountPoint string
		ProcessID            int
	}
	if err = json.Unmarshal(raw, &client); err != nil {
		return "", err
	}
	mount := p.LocalMount
	if !filepath.IsAbs(mount) || mount != client.MountPoint || client.HostName != host {
		return "", errors.New("请选择控制台主机上的挂载点")
	}
	// Verify the live mount and process before passing a path to a local CLI.
	f, err := os.Open(filepath.Join(mount, ".config"))
	if err != nil {
		return "", errors.New("挂载点不可用")
	}
	var cfg struct {
		Format struct{ Name, UUID string }
		Pid    int
	}
	decodeErr := json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&cfg)
	f.Close()
	if decodeErr != nil || cfg.Format.Name != p.Name || cfg.Pid != client.ProcessID {
		return "", errors.New("挂载点与当前会话不一致")
	}
	raw, err = s.runtime.SDK(ctx, p, jfsclient.Request{Operation: "status"})
	if err != nil {
		return "", err
	}
	var st struct{ Setting struct{ UUID string } }
	if json.Unmarshal(raw, &st) != nil || st.Setting.UUID == "" || st.Setting.UUID != cfg.Format.UUID {
		return "", errors.New("挂载点的卷 UUID 不匹配")
	}
	switch a.Op {
	case "server-umount":
		return s.runtime.Command(ctx, p, a.Op, "umount", "--flush", mount)
	case "stats":
		return s.runtime.Command(ctx, p, a.Op, "stats", "--count", "2", mount)
	case "profile":
		return s.runtime.Observation(ctx, p, "profile", "--interval", "1", mount)
	case "debug":
		dir, err := os.MkdirTemp(s.dir, "debug-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		if _, err = s.runtime.Command(ctx, p, a.Op, "debug", "--out-dir", dir, mount); err != nil {
			return "", err
		}
		files, err := filepath.Glob(filepath.Join(dir, "*.zip"))
		if err != nil || len(files) != 1 {
			return "", errors.New("未生成诊断包")
		}
		err = os.Rename(files[0], filepath.Join(s.dir, id+".zip"))
		return "诊断包已生成", err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(mount, filepath.FromSlash(a.Path)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(mount, target)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return "", errors.New("目标位于挂载点之外")
	}
	switch a.Op {
	case "mount-info":
		return s.runtime.Command(ctx, p, a.Op, "info", target)
	case "path-compact":
		return s.runtime.Command(ctx, p, a.Op, "compact", target)
	case "bench":
		return s.runtime.Command(ctx, p, a.Op, "bench", "--big-file-size", "4M", "--small-file-count", "10", target)
	}
	args := []string{"warmup"}
	if a.Op == "cache-check" {
		args = append(args, "--check")
	}
	if a.Op == "cache-evict" {
		args = append(args, "--evict")
	}
	return s.runtime.Command(ctx, p, a.Op, append(args, target)...)
}
