// internal/api/utils.go （新增文件）
package api

import "regexp"

var shortcodeRegexp = regexp.MustCompile(`^[a-zA-Z0-9]+$`)
