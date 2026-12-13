package incus

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/host"
)

type publishedBaseBuildFile struct {
	content string
	mode    string
}

func TestProvisionTrustedHostBaseBuildDefaultsPublishesOpenSSHNerdctlAndDockerBuild(t *testing.T) {
	published := map[string]publishedBaseBuildFile{}
	runner := &fakeRunner{run: func(_ context.Context, _ int, _ string, args []string) (host.Result, error) {
		if len(args) >= 4 && args[0] == "file" && args[1] == "push" {
			payload, err := os.ReadFile(args[2])
			if err != nil {
				return host.Result{}, err
			}
			mode := ""
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--mode" {
					mode = args[i+1]
					break
				}
			}
			published[strings.TrimPrefix(args[3], trustedHostName)] = publishedBaseBuildFile{content: string(payload), mode: mode}
		}
		return host.Result{}, nil
	}}

	if err := New(runner).provisionTrustedHostBaseBuildDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}

	packer := published[trustedHostOpenSSHBaseBuildDir+"/base.pkr.hcl"]
	packerText := strings.Join(strings.Fields(packer.content), " ")
	if packer.mode != "0644" || !strings.Contains(packerText, `source "incus" "base"`) || !strings.Contains(packerText, `script = "setup.sh"`) || !strings.Contains(packerText, `remote_folder = "/root"`) {
		t.Fatalf("unexpected Packer template: mode=%q content=%q", packer.mode, packer.content)
	}
	setup := published[trustedHostOpenSSHBaseBuildDir+"/setup.sh"]
	if setup.mode != "0755" ||
		!strings.Contains(setup.content, "apt-get update") ||
		!strings.Contains(setup.content, "apt-get install -y --no-install-recommends ca-certificates curl iptables openssh-server") ||
		!strings.Contains(setup.content, `NERDCTL_VERSION="2.3.5"`) ||
		!strings.Contains(setup.content, "b697295c623639734aaab737523c808fd3cc8d3046039fd94fff1744e4c317aa") ||
		!strings.Contains(setup.content, "6e4b687f1d138e750a3c8372abc0f81d3d7490b6359c48c0562fc7dfe98859b2") ||
		!strings.Contains(setup.content, "nerdctl-full-${NERDCTL_VERSION}-linux-${NERDCTL_ARCH}.tar.gz") ||
		!strings.Contains(setup.content, "sha256sum -c -") ||
		!strings.Contains(setup.content, `tar -xzf "$nerdctl_archive" -C /usr/local`) ||
		!strings.Contains(setup.content, "/usr/local/bin/nerdctl --version") ||
		!strings.Contains(setup.content, "/usr/local/bin/containerd --version") ||
		!strings.Contains(setup.content, "/usr/local/bin/runc --version") ||
		!strings.Contains(setup.content, "/usr/local/bin/buildkitd --version") ||
		!strings.Contains(setup.content, "systemctl enable containerd.service buildkit.service") ||
		!strings.Contains(setup.content, "rm -rf /var/lib/apt/lists/*") {
		t.Fatalf("unexpected setup script: mode=%q content=%q", setup.mode, setup.content)
	}
	for _, required := range []string{
		`DOCKER_VERSION="29.10.2"`,
		`DOCKER_ARCH="x86_64"`,
		`DOCKER_ARCH="aarch64"`,
		"6813af07af22b513006ef8c5a06ce9de8e19342274fdd300999ebd11ef5501d9",
		"99b00c61e432feedd1c723fb95c9d8b639e7d46948d527346764f467611d205f",
		"https://download.docker.com/linux/static/stable/${DOCKER_ARCH}/docker-${DOCKER_VERSION}.tgz",
		`printf '%s  %s\n' "$DOCKER_SHA256" "$docker_archive" | sha256sum -c -`,
		`install -m 0755 "$tmp_dir/docker/docker" /usr/local/bin/docker`,
		`install -m 0755 "$tmp_dir/docker/$binary" "/usr/local/lib/hacocoon/docker/$binary"`,
	} {
		if !strings.Contains(setup.content, required) {
			t.Fatalf("Docker recipe missing %q", required)
		}
	}
	if strings.Count(setup.content, "curl --proto '=https' --proto-redir '=https' --fail") != 2 {
		t.Fatal("both archive downloads must restrict the original and redirected protocols to HTTPS")
	}
	build := published[trustedHostOpenSSHBaseBuildDir+"/build.sh"]
	if build.mode != "0755" || !strings.Contains(build.content, "haco base build --name ubuntu-26.04-openssh") {
		t.Fatalf("unexpected build helper: mode=%q content=%q", build.mode, build.content)
	}
	readme := published[trustedHostOpenSSHBaseBuildDir+"/README.md"]
	if readme.mode != "0644" || !strings.Contains(readme.content, "~/base-builds/ubuntu-26.04-openssh/build.sh") {
		t.Fatalf("unexpected README: mode=%q content=%q", readme.mode, readme.content)
	}
	if len(published) != 4 {
		t.Fatalf("published files=%d, want 4: %#v", len(published), published)
	}
}
