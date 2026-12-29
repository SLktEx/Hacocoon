package gitrepo

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var directoryPattern = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9._-]{0,254}$")
var ErrDirectoryConflict = errors.New("repository directory unavailable; specify another directory")

func ValidDirectory(name string) bool { return directoryPattern.MatchString(name) }

// RemoteNames extracts presentation only. It must never authorize a Git route.
func RemoteNames(remote string) (owner, name string) {
	u, err := url.Parse(remote)
	if err != nil {
		return "", ""
	}
	name = strings.TrimSuffix(path.Base(u.Path), ".git")
	if !ValidDirectory(name) {
		return "", ""
	}
	owner = path.Base(path.Dir(u.Path))
	if !ValidDirectory(owner) {
		owner = ""
	}
	return owner, name
}

// Registration is serialized with source creation. Reserve the preferred leaf
// before creating any volume, independently of the hash-based catalog order.
func registrationDirectory(sources []Object, remote, id, requested string) (string, error) {
	used := make(map[string]bool)
	for _, source := range sources {
		used[source.directory()] = true
	}
	if requested != "" {
		if !ValidDirectory(requested) || used[requested] {
			return "", ErrDirectoryConflict
		}
		return requested, nil
	}
	owner, name := RemoteNames(remote)
	if name == "" {
		name = id
	}
	if !used[name] {
		return name, nil
	}
	qualified := owner + "-" + name
	if owner != "" && ValidDirectory(qualified) && !used[qualified] {
		return qualified, nil
	}
	return "", ErrDirectoryConflict
}

func (o Object) directory() string {
	if o.Directory != "" {
		return o.Directory
	}
	return o.Repository
}
