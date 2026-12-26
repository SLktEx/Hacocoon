//go:build linux

package incus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
)

const selfBuildGoSHA256 = "625e6b3f7170876645a980a9c5813c1bba8b3182ba2d06f002b8dcbb599b9f1f"
const selfBuildArchiveLimit int64 = 128 << 20

var selfBuildCommitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)
var selfBuildReceiptPattern = regexp.MustCompile(`^artifact_sha256=[a-f0-9]{64} core_receipt_sha256=[a-f0-9]{64} core_passed=[1-9][0-9]{0,5}$`)

type selfBuildFile struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type selfBuildInputs struct {
	Version      int                      `json:"version"`
	SourceCommit string                   `json:"source_commit"`
	GoVersion    string                   `json:"go_version"`
	Files        map[string]selfBuildFile `json:"files"`
	directory    string
}

// Read only the three named public inputs. Copy verified bytes into a private
// test-owned directory before the native fixture can consume them by pathname.
func stageSelfBuildInputs(t *testing.T, ctx context.Context, path string) selfBuildInputs {
	t.Helper()
	if !filepath.IsAbs(path) || storageMeasurementDirectory(path) != nil {
		t.Fatal("explicit project input directory required")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	manifestFile, size, err := openSelfBuildInput(root, "manifest.json")
	if err != nil {
		t.Fatal("project input manifest unavailable")
	}
	defer func() { _ = manifestFile.Close() }()
	if size > 4096 {
		t.Fatal("project input manifest unavailable or oversized")
	}
	manifest, err := io.ReadAll(io.LimitReader(manifestFile, 4097))
	if err != nil {
		t.Fatal("project input manifest unreadable")
	}
	inputs, err := decodeSelfBuildInputs(manifest)
	if err != nil {
		t.Fatal(err)
	}
	inputs.directory = t.TempDir()
	for _, name := range []string{"source.tar", "vendor.tar", "go.tar.gz"} {
		if err := copySelfBuildInput(ctx, root, inputs.directory, name, inputs.Files[name]); err != nil {
			t.Fatal("project input identity or digest changed", err)
		}
	}
	return inputs
}

func decodeSelfBuildInputs(data []byte) (selfBuildInputs, error) {
	var inputs selfBuildInputs
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if len(data) > 4096 || decoder.Decode(&inputs) != nil || decoder.Decode(new(any)) != io.EOF || inputs.Version != 1 || inputs.GoVersion != "1.26.12" || !selfBuildCommitPattern.MatchString(inputs.SourceCommit) || len(inputs.Files) != 3 {
		return inputs, core.ErrInvalidArgument
	}
	for _, name := range []string{"source.tar", "vendor.tar", "go.tar.gz"} {
		file := inputs.Files[name]
		if file.Bytes < 1 || file.Bytes > selfBuildArchiveLimit || !baseFingerprintPattern.MatchString(file.SHA256) {
			return inputs, core.ErrInvalidArgument
		}
	}
	if inputs.Files["go.tar.gz"].SHA256 != selfBuildGoSHA256 {
		return inputs, core.ErrInvalidArgument
	}
	return inputs, nil
}

func openSelfBuildInput(root *os.Root, name string) (*os.File, int64, error) {
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > selfBuildArchiveLimit {
		return nil, 0, core.ErrIncompatibleState
	}
	if stat, ok := before.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		return nil, 0, core.ErrIncompatibleState
	}
	input, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	opened, err := input.Stat()
	if err != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() {
		_ = input.Close()
		return nil, 0, core.ErrIncompatibleState
	}
	if stat, ok := opened.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		_ = input.Close()
		return nil, 0, core.ErrIncompatibleState
	}
	return input, opened.Size(), nil
}

func copySelfBuildInput(ctx context.Context, root *os.Root, directory, name string, expected selfBuildFile) error {
	input, size, err := openSelfBuildInput(root, name)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	if size != expected.Bytes {
		return core.ErrIncompatibleState
	}
	output, err := os.OpenFile(filepath.Join(directory, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	digest := sha256.New()
	count, readErr := io.Copy(io.MultiWriter(output, digest), io.LimitReader(&archiveContextReader{ctx: ctx, reader: input}, expected.Bytes+1))
	closeErr := output.Close()
	if count != expected.Bytes || hex.EncodeToString(digest.Sum(nil)) != expected.SHA256 {
		return core.ErrIncompatibleState
	}
	return errors.Join(readErr, closeErr)
}

func verifyManagedDockerSelfBuild(t *testing.T, ctx context.Context, r *Runtime, environment core.Environment, inputs selfBuildInputs, guest func(string, string) string) string {
	t.Helper()
	const target = "/workspace/nonroot/self-build"
	guest("project capacity and private directories", `python3 -I - <<'PY'
import os
fs = os.statvfs('/workspace/nonroot')
if fs.f_frsize <= 0 or fs.f_bavail * fs.f_frsize < 4 * 1024**3:
    raise SystemExit('project Workspace requires 4 GiB available space')
PY
test ! -e /workspace/nonroot/self-build
install -d -m 0755 /workspace/nonroot/self-build/input /workspace/nonroot/self-build/source /workspace/nonroot/self-build/sdk
install -d -m 0700 -o 1000 -g 1000 /workspace/nonroot/self-build/work /workspace/nonroot/self-build/work/home /workspace/nonroot/self-build/work/cache /workspace/nonroot/self-build/work/tmp`)
	var verification strings.Builder
	for _, name := range []string{"source.tar", "vendor.tar", "go.tar.gz"} {
		result, err := r.runner.Run(ctx, "incus", "file", "push", filepath.Join(inputs.directory, name), environment.RuntimeRef+target+"/input/"+name, "--project", r.project, "--uid", "0", "--gid", "0", "--mode", "0644")
		if err != nil || result.ExitCode != 0 {
			t.Fatal("public project input transfer failed")
		}
		fmt.Fprintf(&verification, "printf '%%s  %%s\\n' '%s' '%s/input/%s' | sha256sum -c\n", inputs.Files[name].SHA256, target, name)
	}
	guest("verified project extraction", verification.String()+`tar --no-same-owner --no-same-permissions -xf /workspace/nonroot/self-build/input/source.tar -C /workspace/nonroot/self-build/source
tar --no-same-owner --no-same-permissions -xf /workspace/nonroot/self-build/input/vendor.tar -C /workspace/nonroot/self-build/source
tar --no-same-owner --no-same-permissions -xzf /workspace/nonroot/self-build/input/go.tar.gz -C /workspace/nonroot/self-build/sdk`)
	guest("non-root offline Hacocoon build and core tests", managedDockerSelfBuild)
	result := inspectManagedDockerSelfBuild(t, guest)
	t.Logf("PASS Hacocoon tracked-source self-build source_commit=%s sdk=go%s linux-amd64 uid=1000 network=none %s", inputs.SourceCommit, inputs.GoVersion, result)
	return result
}

func inspectManagedDockerSelfBuild(t *testing.T, guest func(string, string) string) string {
	t.Helper()
	result := guest("self-build artifact and test receipt", `python3 -I - <<'PY'
import hashlib, json, os, stat
path = '/workspace/nonroot/self-build/work/'
for name in ('haco', 'core-tests.jsonl'):
    limit = 128 * 1024**2 if name == 'haco' else 1024**2
    with os.fdopen(os.open(path + name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as output:
        info = os.fstat(output.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_uid != 1000 or info.st_gid != 1000:
            raise SystemExit('project output ownership changed')
        if info.st_size <= 0 or info.st_size > limit:
            raise SystemExit('project output size invalid')
        digest, count, rows = hashlib.sha256(), 0, []
        while chunk := output.read(min(1024**2, limit + 1 - count)):
            count += len(chunk)
            if count > limit:
                raise SystemExit('project output exceeded limit')
            digest.update(chunk)
            if name == 'core-tests.jsonl':
                rows = [json.loads(line) for line in chunk.splitlines()]
        if count != info.st_size:
            raise SystemExit('project output changed')
        if name == 'haco':
            binary_digest = digest.hexdigest()
passed = [row for row in rows if row.get('Action') == 'pass' and row.get('Test')]
if not passed or any(row.get('Action') in ('fail', 'skip') for row in rows):
    raise SystemExit('core tests did not execute successfully')
print('artifact_sha256=' + binary_digest + ' core_receipt_sha256=' + digest.hexdigest() + ' core_passed=' + str(len(passed)))
PY`)
	if !selfBuildReceiptPattern.MatchString(result) {
		t.Fatal("invalid self-build result receipt")
	}
	return result
}

const managedDockerSelfBuild = `docker --host unix:///run/docker.sock run --rm --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges --user 1000:1000 --workdir /src --cpus 2 --memory 2g --pids-limit 256 \
  --mount type=bind,src=/workspace/nonroot/self-build/source,dst=/src,readonly \
  --mount type=bind,src=/workspace/nonroot/self-build/sdk/go,dst=/go,readonly \
  --mount type=bind,src=/workspace/nonroot/self-build/work,dst=/work \
  --env HOME=/work/home --env GOCACHE=/work/cache --env GOTMPDIR=/work/tmp --env TMPDIR=/work/tmp --env GOPATH=/work/gopath \
  --env GOTOOLCHAIN=local --env GOENV=off --env GOWORK=off --env GOPROXY=off --env GOSUMDB=off --env CGO_ENABLED=0 --env GOMAXPROCS=2 \
  hacocoon-docker-smoke:local /bin/sh -ec '
uid=
while IFS=: read -r key value; do
  if test "$key" = Uid; then set -- $value; test "$1" = 1000; test "$2" = 1000; uid=$2; break; fi
done < /proc/self/status
test "$uid" = 1000
/go/bin/go build -p 2 -mod=vendor -buildvcs=false -o /work/haco ./cmd/haco
/go/bin/go test -p 2 -mod=vendor -count=1 -json ./internal/core > /work/core-tests.jsonl
'`

func TestSelfBuildInputManifest(t *testing.T) {
	valid := selfBuildInputs{Version: 1, SourceCommit: strings.Repeat("a", 40), GoVersion: "1.26.12", Files: map[string]selfBuildFile{
		"source.tar": {Bytes: 1, SHA256: strings.Repeat("a", 64)},
		"vendor.tar": {Bytes: 1, SHA256: strings.Repeat("b", 64)},
		"go.tar.gz":  {Bytes: 1, SHA256: selfBuildGoSHA256},
	}}
	encoded, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeSelfBuildInputs(encoded); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"unknown":      strings.Replace(string(encoded), `"version":1`, `"extra":true,"version":1`, 1),
		"sdk":          strings.Replace(string(encoded), selfBuildGoSHA256, strings.Repeat("f", 64), 1),
		"revision":     strings.Replace(string(encoded), strings.Repeat("a", 40), "invalid", 1),
		"version":      strings.Replace(string(encoded), `"version":1`, `"version":2`, 1),
		"distribution": strings.Replace(string(encoded), "1.26.12", "1.27.5", 1),
		"zero size":    strings.Replace(string(encoded), `"bytes":1`, `"bytes":0`, 1),
		"oversize":     strings.Replace(string(encoded), `"bytes":1`, `"bytes":134217729`, 1),
		"filename":     strings.Replace(string(encoded), "source.tar", "../source.tar", 1),
		"trailing":     string(encoded) + "null",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeSelfBuildInputs([]byte(data)); err == nil {
				t.Fatal("unsafe project input manifest accepted")
			}
		})
	}
}

func TestSelfBuildInputCopy(t *testing.T) {
	for _, kind := range []string{"regular", "symlink", "hardlink", "fifo", "size", "digest", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "source.tar")
			if err := os.WriteFile(path, []byte("public"), 0600); err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256([]byte("public"))
			expected := selfBuildFile{Bytes: 6, SHA256: hex.EncodeToString(digest[:])}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch kind {
			case "symlink":
				if err := os.Symlink(path, filepath.Join(directory, "link")); err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(directory, "link")
			case "hardlink":
				if err := os.Link(path, filepath.Join(directory, "link")); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := syscall.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "size":
				expected.Bytes++
			case "digest":
				expected.SHA256 = strings.Repeat("0", 64)
			case "canceled":
				cancel()
			}
			root, err := os.OpenRoot(directory)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			err = copySelfBuildInput(ctx, root, t.TempDir(), filepath.Base(path), expected)
			if (err == nil) != (kind == "regular") {
				t.Fatalf("copy result for %s: %v", kind, err)
			}
		})
	}
}

func TestSelfBuildReceiptRejectsUntrustedText(t *testing.T) {
	valid := "artifact_sha256=" + strings.Repeat("a", 64) + " core_receipt_sha256=" + strings.Repeat("b", 64) + " core_passed=14"
	if !selfBuildReceiptPattern.MatchString(valid) {
		t.Fatal("valid fixed receipt refused")
	}
	for _, hostile := range []string{valid + "\nprivate", "private\n" + valid, valid + "\x1b[2J", strings.Replace(valid, "=14", "=0", 1), strings.Replace(valid, "=14", "=1000000", 1), strings.Replace(valid, strings.Repeat("a", 64), "private", 1)} {
		if selfBuildReceiptPattern.MatchString(hostile) {
			t.Fatal("untrusted self-build output accepted for logging")
		}
	}
}
