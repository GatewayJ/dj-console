// Package volumename defines identifiers shared by volume registration and provisioning.
package volumename

import "regexp"

const Pattern = `[a-z0-9][a-z0-9\-]{1,38}[a-z0-9]`
const Rule = "请使用 3 至 40 个小写字母、数字或连字符，首尾须为字母或数字"

var valid = regexp.MustCompile("^" + Pattern + "$")

func Valid(name string) bool { return valid.MatchString(name) }

// ExistingPattern follows the JuiceFS v1.4.2 format name rule. Console-created
// volumes and tenant identifiers retain the provisioning limit above.
const ExistingPattern = `[a-z0-9][a-z0-9\-]{1,61}[a-z0-9]`
const ExistingRule = "请使用 3 至 63 个小写字母、数字或连字符，首尾须为字母或数字"

var existing = regexp.MustCompile("^" + ExistingPattern + "$")

func ValidExisting(name string) bool { return existing.MatchString(name) }
