package watcher

import (
	"path/filepath"
	"runtime"
	"strings"
)

func normalizePathForCompare(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(abs)
	}
	return abs
}

func isSameOrSubPath(path, dir string) bool {
	if dir == "" {
		return false
	}
	normPath := normalizePathForCompare(path)
	normDir := normalizePathForCompare(dir)
	if normPath == normDir {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(normDir, sep) {
		normDir += sep
	}
	return strings.HasPrefix(normPath, normDir)
}

func isTempFileName(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".tmp.")
}
