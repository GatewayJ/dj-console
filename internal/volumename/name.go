// Package volumename defines identifiers shared by volume registration and provisioning.
package volumename

import "regexp"

const Pattern = `[a-z0-9][a-z0-9\-]{1,38}[a-z0-9]`
const Rule = "请使用 3 至 40 个小写字母、数字或连字符，首尾须为字母或数字"

var valid = regexp.MustCompile("^" + Pattern + "$")

func Valid(name string) bool { return valid.MatchString(name) }
