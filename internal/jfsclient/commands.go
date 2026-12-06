package jfsclient

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"juicefs-console/internal/filesystem"
)

type CLICommand struct {
	Name, Group, Description string
	Included                 bool
}
type CommandList struct {
	Version  string
	Commands []CLICommand
}

var commandLine = regexp.MustCompile(`^\s+([a-z][a-z0-9-]*)\s{2,}(\S.*)$`)

func (s *Runner) help(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.CLI, append(args, "--help")...)
	cmd.Env = childEnv(filesystem.Profile{})
	data, err := cmd.Output()
	if err != nil {
		return "", errors.New("无法读取 JuiceFS CLI 帮助")
	}
	return string(data), nil
}
func (s *Runner) Commands(ctx context.Context) (CommandList, error) {
	help, err := s.help(ctx)
	if err != nil {
		return CommandList{}, err
	}
	list := CommandList{}
	section, group := "", ""
	for _, line := range strings.Split(help, "\n") {
		if line != "" && line[0] != ' ' {
			section = strings.TrimSpace(line)
			continue
		}
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		switch section {
		case "VERSION:":
			list.Version = text
		case "COMMANDS:":
			if strings.HasSuffix(text, ":") {
				group = strings.TrimSuffix(text, ":")
				continue
			}
			m := commandLine.FindStringSubmatch(line)
			if m != nil {
				list.Commands = append(list.Commands, CLICommand{m[1], group, m[2], !strings.Contains(m[2], "(not included)")})
			}
		}
	}
	if len(list.Commands) == 0 {
		return list, errors.New("CLI 没有返回命令清单")
	}
	return list, nil
}
func (s *Runner) CommandHelp(ctx context.Context, name string) (string, error) {
	list, err := s.Commands(ctx)
	if err != nil {
		return "", err
	}
	for _, cmd := range list.Commands {
		if cmd.Name == name {
			return s.help(ctx, name)
		}
	}
	return "", errors.New("当前 CLI 未列出此命令")
}

// JuiceFS sync resolves each jfs:// host through a process environment variable.
// The command line contains only volume paths; each side authenticates separately.
func (s *Runner) Sync(ctx context.Context, src, dst filesystem.Profile, source, destination string) (string, error) {
	type endpoint struct {
		key, path string
		p         filesystem.Profile
	}
	var args, env []string
	for _, side := range []endpoint{{"JFS_SOURCE", source, src}, {"JFS_TARGET", destination, dst}} {
		if _, err := s.SDK(ctx, side.p, Request{Operation: "sync-directory", Path: side.path}); err != nil {
			return "", err
		}
		meta, err := url.Parse(side.p.MetaURL)
		if err != nil {
			return "", errors.New("元数据地址无效")
		}
		pass := side.p.Auth.Password
		if pass == "" {
			pass = os.Getenv(side.p.MetaPasswordEnv)
		}
		if pass != "" {
			meta.User = url.UserPassword(meta.User.Username(), pass)
		}
		env = append(env, side.key+"="+meta.String())
		u := url.URL{Scheme: "jfs", Host: side.key, Path: strings.TrimSuffix(side.path, "/") + "/"}
		args = append(args, u.String())
	}
	env = append(env, "META_PASSWORD=")
	run := func(identity filesystem.Profile, from, to string) (string, error) {
		return s.command(ctx, identity, "sync", env, "sync", "--dirs", "--links", "--threads", "2", from, to)
	}
	if dst.MountAccess != filesystem.MountReadOnly {
		return run(src, args[0], args[1])
	}
	if src.MountAccess != filesystem.MountReadOnly || src.Name == dst.Name {
		return run(dst, args[0], args[1])
	}
	// The AWS provider chain accepts one identity per process. For two distinct
	// environment-backed volumes, each CLI process gets only its own bucket key.
	stage, err := os.MkdirTemp("", "juicefs-sync-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	local := filepath.ToSlash(stage) + "/"
	if _, err := run(src, args[0], local); err != nil {
		return "", err
	}
	return run(dst, local, args[1])
}
