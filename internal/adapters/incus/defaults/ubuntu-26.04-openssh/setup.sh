#!/bin/sh
set -eu

export DEBIAN_FRONTEND=noninteractive

NERDCTL_VERSION="2.3.5"
DOCKER_VERSION="29.10.2"
case "$(dpkg --print-architecture)" in
  amd64)
    NERDCTL_ARCH="amd64"
    NERDCTL_SHA256="b697295c623639734aaab737523c808fd3cc8d3046039fd94fff1744e4c317aa"
    DOCKER_ARCH="x86_64"
    DOCKER_SHA256="6813af07af22b513006ef8c5a06ce9de8e19342274fdd300999ebd11ef5501d9"
    ;;
  arm64)
    NERDCTL_ARCH="arm64"
    NERDCTL_SHA256="6e4b687f1d138e750a3c8372abc0f81d3d7490b6359c48c0562fc7dfe98859b2"
    DOCKER_ARCH="aarch64"
    DOCKER_SHA256="99b00c61e432feedd1c723fb95c9d8b639e7d46948d527346764f467611d205f"
    ;;
  *)
    echo "unsupported architecture for nerdctl-full/Docker: $(dpkg --print-architecture)" >&2
    exit 1
    ;;
esac

apt-get update
apt-get install -y --no-install-recommends ca-certificates curl iptables openssh-server

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' 0 HUP INT TERM
nerdctl_archive="$tmp_dir/nerdctl-full.tar.gz"

curl --proto '=https' --proto-redir '=https' --fail --location --silent --show-error --retry 3 \
  --output "$nerdctl_archive" \
  "https://github.com/containerd/nerdctl/releases/download/v${NERDCTL_VERSION}/nerdctl-full-${NERDCTL_VERSION}-linux-${NERDCTL_ARCH}.tar.gz"
printf '%s  %s\n' "$NERDCTL_SHA256" "$nerdctl_archive" | sha256sum -c -
tar -xzf "$nerdctl_archive" -C /usr/local

docker_archive="$tmp_dir/docker.tgz"
curl --proto '=https' --proto-redir '=https' --fail --location --silent --show-error --retry 3 \
  --output "$docker_archive" \
  "https://download.docker.com/linux/static/stable/${DOCKER_ARCH}/docker-${DOCKER_VERSION}.tgz"
printf '%s  %s\n' "$DOCKER_SHA256" "$docker_archive" | sha256sum -c -
tar -xzf "$docker_archive" -C "$tmp_dir"

install -d -m 0755 /usr/local/lib/hacocoon/docker
install -m 0755 "$tmp_dir/docker/docker" /usr/local/bin/docker
for binary in containerd containerd-shim-runc-v2 ctr docker-init docker-proxy dockerd runc; do
  install -m 0755 "$tmp_dir/docker/$binary" "/usr/local/lib/hacocoon/docker/$binary"
done

/usr/local/bin/nerdctl --version
/usr/local/bin/containerd --version
/usr/local/bin/runc --version
/usr/local/bin/buildkitd --version
/usr/local/bin/docker --version
/usr/local/lib/hacocoon/docker/dockerd --version
/usr/local/lib/hacocoon/docker/containerd --version
/usr/local/lib/hacocoon/docker/runc --version

# Match the managed OCI roots before any explicit Docker start. Keep Docker's
# containerd separate from nerdctl, including its data, socket and bundled runc.
install -d -m 0755 /etc/docker
cat > /etc/docker/daemon.json <<'HACO_DOCKER_CONFIG'
{
  "data-root": "/var/lib/hacocoon-oci/docker",
  "exec-root": "/run/docker",
  "containerd": "/run/docker/containerd/containerd.sock",
  "group": "root"
}
HACO_DOCKER_CONFIG
chmod 0600 /etc/docker/daemon.json

cat > /etc/docker/containerd.toml <<'HACO_DOCKER_CONTAINERD'
version = 4
root = "/var/lib/hacocoon-oci/docker/containerd/daemon"
state = "/run/docker/containerd"
imports = []
disabled_plugins = ["io.containerd.cri.v1.images", "io.containerd.cri.v1.runtime", "io.containerd.grpc.v1.cri", "io.containerd.nri.v1.nri"]
[plugins."io.containerd.server.v1.grpc"]
  address = "/run/docker/containerd/containerd.sock"
  uid = 0
  gid = 0
[plugins."io.containerd.server.v1.ttrpc"]
  address = "/run/docker/containerd/containerd.sock.ttrpc"
  uid = 0
  gid = 0
[plugins."io.containerd.internal.v1.opt"]
  path = "/var/lib/hacocoon-oci/docker/containerd/opt"
HACO_DOCKER_CONTAINERD

cat > /etc/systemd/system/hacocoon-docker-containerd.service <<'HACO_DOCKER_CONTAINERD_SERVICE'
[Unit]
Description=Hacocoon Docker containerd
ConditionPathIsMountPoint=/var/lib/hacocoon-oci
PartOf=docker.service

[Service]
Type=notify
ExecStart=/usr/local/lib/hacocoon/docker/containerd --config /etc/docker/containerd.toml
Environment=PATH=/usr/local/lib/hacocoon/docker:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
Delegate=yes
KillMode=process
Restart=on-failure
HACO_DOCKER_CONTAINERD_SERVICE

cat > /etc/systemd/system/docker.service <<'HACO_DOCKER_SERVICE'
[Unit]
Description=Hacocoon Docker Engine
ConditionPathIsMountPoint=/var/lib/hacocoon-oci
Requires=hacocoon-docker-containerd.service
After=network.target hacocoon-docker-containerd.service

[Service]
Type=notify
ExecStart=/usr/local/lib/hacocoon/docker/dockerd
Environment=PATH=/usr/local/lib/hacocoon/docker:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
Delegate=yes
KillMode=process
Restart=on-failure

[Install]
WantedBy=multi-user.target
HACO_DOCKER_SERVICE

chmod 0644 /etc/docker/containerd.toml /etc/systemd/system/docker.service /etc/systemd/system/hacocoon-docker-containerd.service
PATH=/usr/local/lib/hacocoon/docker:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
  /usr/local/lib/hacocoon/docker/dockerd --validate --config-file /etc/docker/daemon.json
/usr/local/lib/hacocoon/docker/containerd --config /etc/docker/containerd.toml config dump >/dev/null

# Docker is deliberately not enabled: starting it may resume containers retained
# in an OCI Store. Start it explicitly after Environment creation/initialization.
systemctl enable containerd.service buildkit.service

rm -rf /var/lib/apt/lists/*
