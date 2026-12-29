//go:build linux

// Package sshclient owns desktop SSH files; controller APIs receive public keys only.
package sshclient

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/SLktEx/Hacocoon/internal/client/ssh/config"
	"github.com/SLktEx/Hacocoon/internal/client/ssh/key"
	"github.com/SLktEx/Hacocoon/internal/core"
)

type Controller interface {
	EnvironmentStatus(context.Context, string) (core.EnvironmentStatus, error)
	EnvironmentConnections(context.Context, string) ([]core.ClientConnection, error)
	StartEnvironment(context.Context, string) error
	PrepareEnvironmentSSH(context.Context, string, core.SSHAccessRequest) (core.ClientConnection, error)
	UnforwardEnvironment(context.Context, string, string) error
}
type Desktop struct {
	Home, NativeHome string
	Windows          bool
}
type saved struct {
	Distro     string
	Runtime    string
	PublicKey  string
	Connection core.ClientConnection
}

const include = "Include ~/.ssh/hacocoon/*.conf\n"
const prefix = "# Hacocoon connection "

var namePattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,56}$")

func ResolveDesktop(ctx context.Context) (Desktop, error) {
	if os.Getenv("WSL_INTEROP") == "" && os.Getenv("WSL_DISTRO_NAME") == "" {
		home, err := os.UserHomeDir()
		return Desktop{Home: home}, err
	}
	command := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new(); ConvertTo-Json -Compress $env:USERPROFILE")
	b, err := command.Output()
	if err != nil {
		return Desktop{}, fmt.Errorf("resolve Windows SSH home: %w", err)
	}
	var native string
	if json.Unmarshal(b, &native) != nil || len(native) < 4 || native[1:3] != ":\\" || !((native[0] >= 'A' && native[0] <= 'Z') || (native[0] >= 'a' && native[0] <= 'z')) || strings.ContainsAny(native, "\r\n\x00") {
		return Desktop{}, fmt.Errorf("invalid Windows SSH home")
	}
	home := "/mnt/" + strings.ToLower(native[:1]) + "/" + strings.ReplaceAll(native[3:], "\\", "/")
	return Desktop{Home: home, NativeHome: native, Windows: true}, nil
}

// SetupSelected checks the displayed identity before local changes and at each
// subsequent status observation in the ordinary setup path.
func SetupSelected(ctx context.Context, c Controller, d Desktop, selected core.Environment) (string, error) {
	if !ValidSelection(selected) {
		return "", core.ErrInvalidArgument
	}
	guarded := selectedController{Controller: c, selected: selected}
	if _, err := guarded.EnvironmentStatus(ctx, selected.Name); err != nil {
		return "", err
	}
	return Setup(ctx, guarded, d, selected.Name)
}

type selectedController struct {
	Controller
	selected core.Environment
}

func (c selectedController) EnvironmentStatus(ctx context.Context, name string) (core.EnvironmentStatus, error) {
	status, err := c.Controller.EnvironmentStatus(ctx, name)
	if err != nil {
		return status, err
	}
	if err := CheckSelection(c.selected, status.Environment); err != nil {
		return core.EnvironmentStatus{}, err
	}
	return status, nil
}

// ValidSelection requires an instance identity before any by-name request.
func ValidSelection(env core.Environment) bool {
	return namePattern.MatchString(env.Name) && env.RuntimeRef != "" && env.Workspace.ID != "" && !env.CreatedAt.IsZero()
}

// CheckSelection compares the picker identity only. Other fields, including
// paths and attachments, must come from the authoritative controller response.
func CheckSelection(expected, actual core.Environment) error {
	if !ValidSelection(expected) {
		return core.ErrInvalidArgument
	}
	if actual.Name != expected.Name || actual.RuntimeRef != expected.RuntimeRef || !actual.CreatedAt.Equal(expected.CreatedAt) || actual.Workspace.ID != expected.Workspace.ID || actual.AccessMode != expected.AccessMode {
		return fmt.Errorf("selected Environment changed; select it again: %w", core.ErrIncompatibleState)
	}
	return nil
}

func Setup(ctx context.Context, c Controller, d Desktop, name string) (alias string, resultErr error) {
	if !namePattern.MatchString(name) {
		return "", core.ErrInvalidArgument
	}
	f, err := openFiles(ctx, d.Home, d.Windows)
	if err != nil {
		return "", err
	}
	defer f.close()
	key, err := identity(ctx, f, d)
	if err != nil {
		return "", err
	}
	config, err := f.read("config")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !utf8.Valid(config) || strings.IndexByte(string(config), 0) >= 0 {
		return "", fmt.Errorf("SSH config must use UTF-8 text")
	}
	config = []byte(strings.TrimPrefix(string(config), "\ufeff"))
	for _, line := range strings.Split(string(config), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && strings.EqualFold(fields[0], "Host") {
			for _, host := range fields[1:] {
				if strings.Trim(host, "\"") == "haco-"+name {
					return "", fmt.Errorf("SSH alias already belongs to user configuration: %w", core.ErrAlreadyExists)
				}
			}
		}
	}
	if !strings.HasPrefix(string(config), include) {
		if err = f.replace("config", append([]byte(include), config...)); err != nil {
			return "", err
		}
	}
	path := "hacocoon/" + name + ".conf"
	var previous saved
	old, err := f.read(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if len(old) > 0 {
		first, _, _ := strings.Cut(string(old), "\n")
		if !strings.HasPrefix(first, prefix) || json.Unmarshal([]byte(strings.TrimPrefix(first, prefix)), &previous) != nil {
			return "", fmt.Errorf("existing SSH entry is not managed by this client")
		}
	}
	if previous.Distro != "" && previous.Distro != os.Getenv("WSL_DISTRO_NAME") {
		return "", core.ErrIncompatibleState
	}
	status, err := c.EnvironmentStatus(ctx, name)
	if err != nil {
		return "", err
	}
	if previous.Runtime != "" && previous.Runtime != status.Environment.RuntimeRef {
		return "", fmt.Errorf("SSH alias is bound to another Environment; disconnect its owned entry first: %w", core.ErrIncompatibleState)
	}
	if (status.State != core.EnvironmentRunning && status.State != core.EnvironmentStopped) || status.Environment.RuntimeRef == "" {
		return "", core.ErrIncompatibleState
	}
	if previous.Runtime == status.Environment.RuntimeRef && previous.PublicKey == key {
		connections, err := c.EnvironmentConnections(ctx, name)
		if err != nil {
			return "", err
		}
		for _, actual := range connections {
			if actual.Port == 0 && sameConnection(actual, previous.Connection) {
				if actual.HostPublicKey != previous.Connection.HostPublicKey {
					return "", fmt.Errorf("SSH host key changed for the same Environment")
				}
				text, known, err := render(name, previous)
				if err != nil {
					return "", err
				}
				if err = f.replace(knownPath(previous), []byte(known)); err != nil {
					return "", err
				}
				if err = f.replace(path, []byte(text)); err != nil {
					return "", err
				}
				return "haco-" + name, nil
			}
		}
	}
	conn, err := c.PrepareEnvironmentSSH(ctx, name, core.SSHAccessRequest{PublicKey: key})
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			resultErr = errors.Join(resultErr, fmt.Errorf("prepared SSH connection %q retained for inspection: %w", conn.ID, core.ErrRecoveryRequired))
		}
	}()
	observed, err := c.EnvironmentStatus(ctx, name)
	if err != nil {
		return "", err
	}
	if observed.Environment.RuntimeRef != status.Environment.RuntimeRef {
		return "", core.ErrRecoveryRequired
	}
	next := saved{Runtime: status.Environment.RuntimeRef, PublicKey: key, Connection: conn}
	if d.Windows {
		next.Distro = os.Getenv("WSL_DISTRO_NAME")
		if next.Distro == "" {
			return "", core.ErrIncompatibleState
		}
	}
	if previous.Connection.Target != nil && conn.Target != nil && previous.Connection.Target.Instance != conn.Target.Instance {
		return "", core.ErrIncompatibleState
	}
	text, known, err := render(name, next)
	if err != nil {
		return "", err
	}
	if previous.Runtime == next.Runtime && previous.Connection.HostPublicKey != "" && previous.Connection.HostPublicKey != conn.HostPublicKey {
		return "", fmt.Errorf("SSH host key changed for the same Environment")
	}
	knownPath := knownPath(next)
	if err = f.replace(knownPath, []byte(known)); err != nil {
		return "", err
	}
	if err = f.replace(path, []byte(text)); err != nil {
		return "", err
	}
	keep = true
	return "haco-" + name, nil
}
func sameConnection(a, b core.ClientConnection) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.Host == b.Host && a.Port == b.Port && a.TargetPort == b.TargetPort && a.User == b.User && reflect.DeepEqual(a.Target, b.Target)
}
func knownPath(s saved) string {
	hash := sha256.Sum256([]byte(s.Runtime + "\n" + s.Connection.HostPublicKey))
	return fmt.Sprintf("hacocoon/known-%x", hash[:16])
}
func render(name string, s saved) (string, string, error) {
	c := s.Connection
	command, commandErr := sshconfig.StreamCommand(c.Target, s.Distro)
	key, err := sshkey.NormalizePublicKey(c.HostPublicKey)
	if err != nil || commandErr != nil || c.Target.Environment != name || c.Target.Grant != c.ID || c.Host != "" || c.Kind != "ssh" || c.User != "root" || c.TargetPort != 22 || c.Port != 0 || !namePattern.MatchString(name) || s.Runtime == "" {
		return "", "", core.ErrIncompatibleState
	}
	meta, err := json.Marshal(s)
	if err != nil {
		return "", "", err
	}
	alias := "haco-" + name
	content := fmt.Sprintf("%s%s\nHost %s\n  HostName %s\n  User root\n  IdentityFile ~/.ssh/hacocoon/identity\n  IdentitiesOnly yes\n  StrictHostKeyChecking yes\n  HostKeyAlias %s\n  UserKnownHostsFile ~/.ssh/%s\n  GlobalKnownHostsFile none\n  CheckHostIP no\n  ProxyCommand %s\n  ProxyJump none\n  ForwardAgent no\n  ClearAllForwardings no\n  GatewayPorts no\n  PermitLocalCommand no\n", prefix, meta, alias, alias, alias, knownPath(s), command)
	return content, alias + " " + key + "\n", nil
}
func identity(ctx context.Context, f *files, d Desktop) (string, error) {
	const pub = "hacocoon/identity.pub"
	b, err := f.read(pub)
	if err == nil {
		private, err := f.root.OpenFile("hacocoon/identity", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return "", err
		}
		err = regular(private)
		private.Close()
		if err != nil {
			return "", err
		}
		return sshkey.NormalizePublicKey(string(b))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if _, err := f.root.Lstat("hacocoon/identity"); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("SSH identity is incomplete; preserve it and inspect before retrying")
	}
	// Unique staging directory avoids ssh-keygen overwrite prompts after a crash.
	stage, err := os.MkdirTemp(filepath.Join(d.Home, ".ssh", "hacocoon"), "key-")
	if err != nil {
		return "", err
	}
	binary := "ssh-keygen"
	target := filepath.Join(stage, "identity")
	if d.Windows {
		binary = "ssh-keygen.exe"
		rel, err := filepath.Rel(d.Home, target)
		if err != nil {
			return "", err
		}
		target = d.NativeHome + "\\" + strings.ReplaceAll(rel, "/", "\\")
	}
	command := exec.CommandContext(ctx, binary, "-q", "-t", "ed25519", "-N", "", "-f", target)
	if err = command.Run(); err != nil {
		return "", fmt.Errorf("generate client SSH identity: %w", err)
	}
	relative := "hacocoon/" + filepath.Base(stage) + "/identity"
	b, err = f.read(relative + ".pub")
	if err != nil {
		return "", err
	}
	key, err := sshkey.NormalizePublicKey(string(b))
	if err != nil {
		return "", err
	}
	if err = f.root.Rename(relative, "hacocoon/identity"); err != nil {
		return "", err
	}
	if err = f.root.Rename(relative+".pub", pub); err != nil {
		return "", err
	}
	_ = f.root.Remove("hacocoon/" + filepath.Base(stage))
	return key, nil
}
