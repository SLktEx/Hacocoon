//go:build linux

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	awsplugin "github.com/SLktEx/Hacocoon/internal/adapters/aws"
	"github.com/SLktEx/Hacocoon/internal/core"
)

type s3DownloadFixture struct {
	fakeAWSClient
	spec        awsplugin.GetSpec
	receipt     core.CapabilityResult
	interrupted bool
}

func (f *s3DownloadFixture) DownloadS3(_ context.Context, spec awsplugin.GetSpec, out io.Writer) (core.CapabilityResult, error) {
	f.spec = spec
	f.calls++
	if _, err := io.WriteString(out, "downloaded object"); err != nil {
		return core.CapabilityResult{}, err
	}
	if f.interrupted {
		return core.CapabilityResult{}, errors.New("transfer interrupted")
	}
	return f.receipt, nil
}

func TestS3CopyPublishesOnlyAfterVerifiedReceipt(t *testing.T) {
	const object = "downloaded object"
	const url = "s3://example-bucket/releases/object"
	receipt, err := json.Marshal(awsplugin.DownloadReceipt{Bytes: int64(len(object)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(object)))})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                         string
		output                       string
		interrupted                  bool
		wantCode                     int
		wantFile, stdout, diagnostic string
	}{
		{"verified", string(receipt), false, 0, object, "Downloaded and verified.\n", "approval"},
		{"mismatched bytes", `{"bytes":42,"sha256":"bad"}`, false, 1, "original", "", "receipt did not verify"},
		{"interrupted after bytes", "", true, 1, "original", "", "transfer interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "object")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			client := &s3DownloadFixture{
				fakeAWSClient: fakeAWSClient{envs: []core.Environment{{Name: "dev"}}},
				receipt:       core.CapabilityResult{RequestID: "download-1", Provider: awsplugin.Capability, ExecutionState: core.CapabilitySucceeded, AuditComplete: true, Output: tc.output},
				interrupted:   tc.interrupted,
			}
			var out, diagnostic bytes.Buffer
			code := awsCommand(t.Context(), client, []string{"s3", "cp", "--profile", "build", "--region", "us-east-1", url, path}, &out, &diagnostic)
			if code != tc.wantCode || out.String() != tc.stdout || !strings.Contains(diagnostic.String(), tc.diagnostic) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, &out, &diagnostic)
			}
			wantSpec := awsplugin.GetSpec{Environment: "dev", URL: url, Profile: "build", Region: "us-east-1"}
			if client.calls != 1 || client.spec != wantSpec {
				t.Fatalf("calls=%d request=%+v", client.calls, client.spec)
			}
			requireDownloadDestination(t, path, tc.wantFile)
		})
	}
}

// Verify what a subsequent reader sees and that the private staging area was removed.
func requireDownloadDestination(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("file=%q err=%v", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected staged files %v, err=%v", entries, err)
	}
}

func TestS3CopyRejectsUnusableRequestBeforeTransfer(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "result")
	legacy := &fakeAWSClient{}
	for _, tc := range []struct {
		args       []string
		code       int
		diagnostic string
	}{
		{[]string{"s3", "cp", "--invalid"}, 2, "Usage:"},
		{[]string{"s3", "cp", "s3://example-bucket/key", dest}, 2, "select an Environment"},
		{[]string{"s3", "cp", "--env", "dev", "s3://example-bucket/key", dest}, 1, "downloads are unavailable"},
	} {
		var out, diagnostic bytes.Buffer
		code := awsCommand(t.Context(), legacy, tc.args, &out, &diagnostic)
		if code != tc.code || out.Len() != 0 || !strings.Contains(diagnostic.String(), tc.diagnostic) || legacy.calls != 0 {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q calls=%d", tc.args, code, &out, &diagnostic, legacy.calls)
		}
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected destination: %v", err)
	}
}
