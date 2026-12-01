//go:build unix

package incus

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Keep the installation selected by the controller's PATH, but only execute a
// binary whose file and path components are controlled by root or this user.
func incusProcessExecutable() (string, error) {
	path, err := exec.LookPath("incus")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("expected a clean absolute path for the Incus executable")
	}
	resolved, info, err := resolveIncusPath(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("invalid Incus executable at %q", path)
	}
	return resolved, nil
}

func resolveIncusPath(path string) (string, os.FileInfo, error) {
	// Resolve symlinks component by component so a writable, indirect path
	// cannot appear trustworthy simply because it points to a protected file.
	current := "/"
	parts := strings.Split(path, "/")
	var info os.FileInfo
	var err error
	links := 0
	for len(parts) != 0 {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}
		current = filepath.Join(current, part)
		info, err = os.Lstat(current)
		if err != nil {
			return "", nil, err
		}
		stat := info.Sys().(*syscall.Stat_t)
		if stat.Uid != 0 && uint64(stat.Uid) != uint64(os.Geteuid()) {
			return "", nil, fmt.Errorf("untrusted owner in Incus executable path at %q", current)
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 {
			links++
			if links > 40 {
				return "", nil, fmt.Errorf("too many links in Incus executable path")
			}
			target, err := os.Readlink(current)
			if err != nil {
				return "", nil, err
			}
			current = filepath.Dir(current)
			if filepath.IsAbs(target) {
				current = "/"
			}
			parts = append(strings.Split(target, "/"), parts...)
			continue
		}
		// A trusted sticky directory such as /tmp protects existing entries
		// from replacement by other users; we validate the child owner too.
		if mode.Perm()&022 != 0 && (!mode.IsDir() || mode&os.ModeSticky == 0) {
			return "", nil, fmt.Errorf("writable Incus executable path at %q", current)
		}
	}
	return current, info, nil
}
