# Ubuntu 26.04 + OpenSSH Base

This managed build context creates `ubuntu-26.04-openssh` from `images:ubuntu/26.04` using Packer in trusted `haco-host` and a separate nested Incus build instance. It installs `openssh-server`, the full `nerdctl` v2.3.5 distribution and [Docker 29.10.2](https://docs.docker.com/engine/release-notes/29/#29102).

The `nerdctl-full` archive provides the bundled container runtime and build tooling, including `nerdctl`, `containerd`, `runc`, BuildKit, and CNI plugins. The official upstream archive is installed with a pinned SHA-256 digest for amd64 and arm64, and the containerd and BuildKit systemd services are enabled for subsequent boots.

Docker's official static archive is also pinned separately for amd64 and arm64.
The CLI is installed at `/usr/local/bin/docker`, and engine-side binaries are
isolated under `/usr/local/lib/hacocoon/docker`. Its services require an attached
OCI Store and remain stopped until explicitly started inside the prepared
Environment. They use a private containerd and the existing managed storage
roots. See [Docker in the managed Base](../../../../../docs/design/persistent-oci-store.md#docker-in-the-managed-base)
for startup, data retention, permissions and the remaining real-host acceptance.

From trusted `haco-host`, run:

```bash
~/base-builds/ubuntu-26.04-openssh/build.sh
```

Then inspect the published Base with:

```bash
haco base inspect ubuntu-26.04-openssh
```

`haco setup` reconciles this directory, so copy it elsewhere before making local customizations.
