package jfsclient

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/juicedata/juicefs/pkg/acl"
	"github.com/juicedata/juicefs/pkg/meta"
	jfs "github.com/juicedata/juicefs/sdk/go"
)

// Require a complete rule to give the UI predictable replacement semantics.
func ParseACL(text string) (*acl.Rule, error) {
	rule := acl.EmptyRule()
	seen := map[string]bool{}
	for _, entry := range strings.Split(text, ",") {
		f := strings.Split(strings.TrimSpace(entry), ":")
		if len(f) != 3 || len(f[2]) != 1 || f[2][0] < '0' || f[2][0] > '7' {
			return nil, errors.New("ACL 格式示例 u::7,g::5,o::0,m::5,u:1001:4")
		}
		perm := uint16(f[2][0] - '0')
		if f[1] == "" {
			switch f[0] {
			case "u":
				rule.Owner = perm
			case "g":
				rule.Group = perm
			case "m":
				rule.Mask = perm
			case "o":
				rule.Other = perm
			default:
				return nil, errors.New("ACL 类型无效")
			}
		} else {
			id, e := strconv.ParseUint(f[1], 10, 32)
			if e != nil || strconv.FormatUint(id, 10) != f[1] {
				return nil, errors.New("UID 或 GID 无效")
			}
			item := acl.Entry{Id: uint32(id), Perm: perm}
			switch f[0] {
			case "u":
				rule.NamedUsers = append(rule.NamedUsers, item)
			case "g":
				rule.NamedGroups = append(rule.NamedGroups, item)
			default:
				return nil, errors.New("命名 ACL 条目需要使用 u 或 g")
			}
		}
		k := f[0] + ":" + f[1]
		if seen[k] {
			return nil, errors.New("ACL 包含重复条目")
		}
		seen[k] = true
	}
	if !seen["u:"] || !seen["g:"] || !seen["o:"] || !seen["m:"] {
		return nil, errors.New("请填写所有者、所属组、其他用户和权限掩码")
	}
	slices.SortFunc(rule.NamedUsers, orderACL)
	slices.SortFunc(rule.NamedGroups, orderACL)
	return rule, nil
}
func orderACL(a, b acl.Entry) int {
	if a.Id < b.Id {
		return -1
	}
	if a.Id > b.Id {
		return 1
	}
	return 0
}
func displayACL(rule *acl.Rule) string {
	var parts []string
	for _, v := range []struct {
		t string
		p uint16
	}{{"u", rule.Owner}, {"g", rule.Group}, {"o", rule.Other}, {"m", rule.Mask}} {
		if v.p <= 7 {
			parts = append(parts, fmt.Sprintf("%s::%d", v.t, v.p))
		}
	}
	for _, v := range rule.NamedUsers {
		parts = append(parts, fmt.Sprintf("u:%d:%d", v.Id, v.Perm))
	}
	for _, v := range rule.NamedGroups {
		parts = append(parts, fmt.Sprintf("g:%d:%d", v.Id, v.Perm))
	}
	return strings.Join(parts, ",")
}
func aclAction(c *jfs.Client, r Request, enabled bool) (any, error) {
	if !enabled {
		return nil, errors.New("此卷尚未启用 POSIX ACL")
	}
	i, err := c.Stat(r.Path)
	if err != nil {
		return nil, err
	}
	kind := uint8(acl.TypeAccess)
	if r.Kind == "default" {
		if !i.IsDir() {
			return nil, errors.New("默认 ACL 只适用于目录")
		}
		kind = acl.TypeDefault
	}
	st := i.Sys().(*jfs.Stat)
	gids, err := os.Getgroups()
	if err != nil {
		return nil, err
	}
	groups := []uint32{uint32(os.Getegid())}
	for _, g := range gids {
		groups = append(groups, uint32(g))
	}
	ctx := meta.NewContext(uint32(os.Getpid()), uint32(os.Geteuid()), groups)
	defer ctx.Cancel()
	conf := meta.DefaultConf()
	conf.NoBGJob = true
	conf.ReadOnly = r.Operation == "acl"
	client := meta.NewClient(r.MetaURL, conf)
	defer client.Shutdown()
	if _, e := client.Load(true); e != nil {
		return nil, errors.New("无法读取卷配置")
	}
	if r.Operation == "acl-set" {
		rule, e := ParseACL(r.Rule)
		if e != nil {
			return nil, e
		}
		if st := client.SetFacl(ctx, meta.Ino(st.Inode), kind, rule); st != 0 {
			return nil, st
		}
		return nil, nil
	}
	rule := acl.EmptyRule()
	if errno := client.GetFacl(ctx, meta.Ino(st.Inode), kind, rule); errno != 0 {
		if errno == meta.ENOATTR {
			return map[string]string{"rule": ""}, nil
		}
		return nil, errno
	}
	return map[string]string{"rule": displayACL(rule)}, nil
}
