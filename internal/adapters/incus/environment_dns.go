package incus

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/SLktEx/Hacocoon/internal/core"
)

// ConfigureEnvironmentDNS enables the installed Standard component before the
// runtime is served. The source is a trusted product companion, never guest input.
func (r *Runtime) ConfigureEnvironmentDNS(source string) error {
	if r == nil {
		return core.ErrInvalidArgument
	}
	canonical, _, err := trustedClientSource(source)
	if err != nil {
		return err
	}
	r.environmentDNS = canonical
	return nil
}

func (r *Runtime) provisionEnvironmentDNS(ctx context.Context, ref string) error {
	if r.environmentDNS == "" && !r.directDevelopment {
		return nil
	}
	if err := validateManagedInstanceRef(ref); err != nil {
		return err
	}
	marker, err := r.runner.Run(ctx, "incus", "config", "get", ref, managedEnvironmentMarkerKey, "--project", r.project)
	if err != nil {
		return err
	}
	if marker.StdoutTruncated || strings.TrimSpace(marker.Stdout) != managedEnvironmentMarkerValue {
		return core.ErrIncompatibleState
	}
	modeResult, err := r.runner.Run(ctx, "incus", "config", "get", ref, environmentDNSModeKey, "--project", r.project)
	if err != nil || modeResult.StdoutTruncated {
		return core.ErrRuntimeUnavailable
	}
	mode := core.DNSMode(strings.TrimSpace(modeResult.Stdout))
	if !mode.Valid() {
		return core.ErrIncompatibleState
	}
	if mode.Effective() == core.DNSDisabled {
		if _, err := r.runner.Run(ctx, "incus", "exec", ref, "--project", r.project, "--", "/bin/sh", "-ec", environmentDNSDisable); err != nil {
			return fmt.Errorf("disable Environment name resolution: %w", core.ErrRuntimeUnavailable)
		}
		return nil
	}
	if r.directDevelopment {
		// Restored images may retain a loopback-only managed resolver. Use
		// the guest's dedicated Incus bridge address, never host resolv.conf.
		address, err := r.runner.Run(ctx, "incus", "network", "get", r.bridgeName(ref), "ipv4.address", "--project", sandboxBridgeResourceProject)
		if err != nil || address.StdoutTruncated {
			return core.ErrRuntimeUnavailable
		}
		prefix, err := netip.ParsePrefix(strings.TrimSpace(address.Stdout))
		if err != nil || !prefix.Addr().Is4() {
			return core.ErrIncompatibleState
		}
		script := environmentDNSDisable + "printf 'nameserver %s\\n' \"$1\" > /etc/resolv.conf\n"
		_, err = r.runner.Run(ctx, "incus", "exec", ref, "--project", r.project, "--", "/bin/sh", "-ec", script, "haco-dns", prefix.Addr().String())
		return err
	}
	source, digest, err := trustedClientSource(r.environmentDNS)
	if err != nil {
		return err
	}
	if _, err = r.runner.Run(ctx, "incus", "file", "push", source, ref+"/usr/local/libexec/hacocoon-dns.next", "--project", r.project, "--create-dirs", "--uid", "0", "--gid", "0", "--mode", "0755"); err != nil {
		return fmt.Errorf("install Environment DNS companion: %w", err)
	}
	result, err := r.runner.Run(ctx, "incus", "exec", ref, "--project", r.project, "--", "sha256sum", "/usr/local/libexec/hacocoon-dns.next")
	fields := strings.Fields(result.Stdout)
	if err != nil || len(fields) != 2 || fields[0] != digest {
		return fmt.Errorf("verify Environment DNS companion: %w", core.ErrIncompatibleState)
	}
	result, err = r.runner.Run(ctx, "incus", "exec", ref, "--project", r.project, "--", "/bin/sh", "-ec", environmentDNSSetup)
	if err != nil {
		return fmt.Errorf("configure Environment name resolution (%s): %w", dnsSetupFailureStage(result.Stderr), err)
	}
	return nil
}

func dnsSetupFailureStage(output string) string {
	stage := "unknown"
	unitExit := -1
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "HACO_DNS_UNIT_EXIT=") {
			value, err := strconv.Atoi(strings.TrimPrefix(line, "HACO_DNS_UNIT_EXIT="))
			if err == nil && value >= 0 && value <= 255 {
				unitExit = value
			}
		}
		switch line {
		case "HACO_DNS_STAGE=start", "HACO_DNS_STAGE=manager", "HACO_DNS_STAGE=install", "HACO_DNS_STAGE=unit", "HACO_DNS_STAGE=reload", "HACO_DNS_STAGE=enable", "HACO_DNS_STAGE=restart", "HACO_DNS_STAGE=active", "HACO_DNS_STAGE=resolver":
			stage = strings.TrimPrefix(line, "HACO_DNS_STAGE=")
		}
	}
	if (stage == "start" || stage == "restart" || stage == "active") && unitExit >= 0 {
		return fmt.Sprintf("%s; service_exit=%d", stage, unitExit)
	}
	return stage
}

const environmentDNSSetup = `stage=install
trap 'code=$?; if [ "$code" -ne 0 ]; then printf "HACO_DNS_STAGE=%s\n" "$stage" >&2; if [ "$stage" = start ] || [ "$stage" = restart ] || [ "$stage" = active ]; then unit_exit=$(systemctl show -p ExecMainStatus --value hacocoon-dns.service 2>/dev/null || :); printf "HACO_DNS_UNIT_EXIT=%s\n" "$unit_exit" >&2; fi; fi' EXIT
changed=false
if test ! -L /usr/local/libexec/hacocoon-dns && test -f /usr/local/libexec/hacocoon-dns && cmp -s /usr/local/libexec/hacocoon-dns.next /usr/local/libexec/hacocoon-dns; then
  rm /usr/local/libexec/hacocoon-dns.next
else
  mv -T /usr/local/libexec/hacocoon-dns.next /usr/local/libexec/hacocoon-dns
  changed=true
fi
stage=unit
test -d /etc/systemd/system
test ! -L /etc/systemd/system/hacocoon-dns.service
if [ -e /usr/local/bin/haco ] || [ -L /usr/local/bin/haco ]; then
  test -L /usr/local/bin/haco
  test "$(readlink /usr/local/bin/haco)" = /usr/local/libexec/hacocoon-dns
else
  ln -s /usr/local/libexec/hacocoon-dns /usr/local/bin/haco
fi
unit_content=$(cat <<'HACO_DNS_UNIT'
[Unit]
Description=Hacocoon policy-bound name resolution
After=network.target
[Service]
Type=notify
NotifyAccess=main
TimeoutStartSec=15
ExecStart=/usr/local/libexec/hacocoon-dns _dns-agent
Restart=on-failure
RestartSec=1
NoNewPrivileges=true
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
RestrictAddressFamilies=AF_INET AF_UNIX
[Install]
WantedBy=multi-user.target
HACO_DNS_UNIT
)
if test ! -f /etc/systemd/system/hacocoon-dns.service || [ "$(cat /etc/systemd/system/hacocoon-dns.service)" != "$unit_content" ]; then
  printf '%s\n' "$unit_content" > /etc/systemd/system/hacocoon-dns.service
  changed=true
fi
stage=manager
attempt=0
until systemctl show --property=Version --value >/dev/null 2>&1; do
  attempt=$((attempt + 1))
  if [ "$attempt" -ge 60 ]; then exit 1; fi
  sleep 0.5
done
stage=reload
systemctl daemon-reload
stage=enable
systemctl enable hacocoon-dns.service
if "$changed"; then
  stage=restart
  systemctl restart hacocoon-dns.service
else
  stage=start
  systemctl start hacocoon-dns.service
fi
stage=active
systemctl is-active --quiet hacocoon-dns.service
stage=resolver
test ! -d /etc/resolv.conf
rm -f /etc/resolv.conf
printf 'nameserver 127.0.0.1\noptions timeout:2 attempts:2\n' > /etc/resolv.conf
`

// Even a guest that starts its own stub is denied by the controller's mode check.
// The resolver file has no external fallback after disabling the managed unit.
const environmentDNSDisable = `attempt=0
until systemctl show --property=Version --value >/dev/null 2>&1; do
 attempt=$((attempt + 1)); test "$attempt" -lt 60; sleep 0.5
done
load_state=$(systemctl show --property=LoadState --value hacocoon-dns.service)
case "$load_state" in
 loaded) systemctl disable --now hacocoon-dns.service ;;
 not-found) ;;
 *) exit 1 ;;
esac
active_state=$(systemctl show --property=ActiveState --value hacocoon-dns.service)
case "$active_state" in inactive|failed) ;; *) exit 1 ;; esac
test ! -d /etc/resolv.conf
rm -f /etc/resolv.conf
printf 'nameserver 127.0.0.1\noptions timeout:1 attempts:1\n' > /etc/resolv.conf
`
