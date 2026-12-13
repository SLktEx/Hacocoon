#!/usr/bin/env bash
set -euo pipefail

if [[ "${HACO_E2E_INCUS:-}" != "1" ]]; then
  echo "SKIP: set HACO_E2E_INCUS=1 on a supported Incus host"
  exit 0
fi

for command in go incus mktemp grep sha256sum python3; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "missing required command: $command" >&2
    exit 1
  }
done

incus version >/dev/null

root="$(mktemp -d)"
workspace="$root/workspace"
haco="$root/haco"
haco_host="$root/haco-host"
controller="$root/haco-controller"
controller_log="$root/controller.log"
control_socket="$root/control.sock"
environment="e2e-$$"
runtime_ref="haco-$environment"
client_environment="client-e2e-$$"
client_runtime_ref="haco-$client_environment"
trusted_host_ref="haco-host"
trusted_control_socket="/var/lib/hacocoon-control.sock"
trusted_product_haco="/usr/local/bin/haco"
trusted_client="/usr/local/bin/haco-host"
trusted_client_mode="controller"
export HACO_ROOT="$root/haco-root"
export HACO_CONTROL_SOCKET="$control_socket"
created=0
client_created=0
trusted_host_created=0
controller_pid=""

cleanup() {
  set +e
  if [[ "$client_created" == "1" ]]; then
    incus delete "$client_runtime_ref" --project hacocoon --force >/dev/null 2>&1 || true
  fi
  if [[ "$created" == "1" ]]; then
    "$haco_host" env delete -f "$environment" >/dev/null 2>&1 || \
      incus delete "$runtime_ref" --project hacocoon --force >/dev/null 2>&1 || true
  fi
  if [[ "$trusted_host_created" == "1" ]]; then
    marker="$(incus config get "$trusted_host_ref" user.hacocoon.role --project hacocoon 2>/dev/null || true)"
    if [[ "$marker" == "trusted-host" ]]; then
      incus delete "$trusted_host_ref" --project hacocoon --force >/dev/null 2>&1 || true
    fi
  fi
  if [[ -n "$controller_pid" ]]; then
    kill "$controller_pid" >/dev/null 2>&1 || true
    wait "$controller_pid" >/dev/null 2>&1 || true
  fi
  rm -rf "$root"
}
trap cleanup EXIT

run_host_setup() {
  local setup_exit diagnostics="$PWD/tools/ci_diagnostics.py"
  if "$haco" setup; then
    return 0
  else
    setup_exit=$?
  fi
  # Keep the original failure, and observe only fixed receipt fields before
  # cleanup removes this journey's private state. Never print private output.
  (cd "$root" && python3 "$diagnostics" --initial-image-result incus-fixture --packer-result) || \
    printf '%s\n' '{"operation":"initial_image_receipt","state":"unavailable"}' >&2
  return "$setup_exit"
}

mkdir -p "$workspace"
printf 'from-host\n' > "$workspace/host.txt"

# The controller installs its sibling clients in the trusted Host. Keep these
# payloads usable with the clean guest environment and measure the processes
# that run in the physical runner's GOCOVERDIR.
go build -cover=false -o "$root/" ./cmd/haco ./cmd/haco-host ./cmd/haco-notify
if [[ -n "${GOCOVERDIR:-}" ]]; then
  mkdir "$root/measured"
  go build -cover -o "$root/measured/" ./cmd/haco ./cmd/haco-host
  haco="$root/measured/haco"
  haco_host="$root/measured/haco-host"
fi
go build -o "$controller" ./cmd/haco-controller

# Product help and argument validation must work before runtime/controller state
# is initialized, without delegating to the legacy CLI.
"$haco" --version >/dev/null
"$haco" help >/dev/null
product_unknown_stdout="$root/product-unknown-stdout"
product_unknown_stderr="$root/product-unknown-stderr"
set +e
"$haco" env >"$product_unknown_stdout" 2>"$product_unknown_stderr"
product_unknown_exit=$?
set -e
[[ "$product_unknown_exit" == "2" ]] || {
  echo "product haco accepted env without a subcommand" >&2
  exit 1
}
[[ ! -s "$product_unknown_stdout" ]] || {
  echo "product haco argument rejection unexpectedly produced stdout" >&2
  exit 1
}
grep -Fxq '  haco env <command>' "$product_unknown_stderr" || {
  echo "product haco did not show Environment usage" >&2
  cat "$product_unknown_stderr" >&2 || true
  exit 1
}

"$controller" >"$controller_log" 2>&1 &
controller_pid=$!
for _ in $(seq 1 100); do
  [[ -S "$control_socket" ]] && break
  if ! kill -0 "$controller_pid" >/dev/null 2>&1; then
    cat "$controller_log" >&2 || true
    echo "haco-controller exited before creating its Unix socket" >&2
    exit 1
  fi
  sleep 0.05
done
[[ -S "$control_socket" ]] || {
  cat "$controller_log" >&2 || true
  echo "haco-controller did not create $control_socket" >&2
  exit 1
}

run_host_setup
trusted_host_created=1
[[ "$(incus config device get "$trusted_host_ref" eth0 network --project hacocoon)" == "haco-host0" ]] || {
  echo "trusted host did not receive its explicit dedicated bridge" >&2
  exit 1
}
[[ "$(incus network get haco-host0 user.hacocoon.owner --project default)" == "trusted-host-network-v1" ]] || {
  echo "trusted-host bridge ownership mismatch" >&2
  exit 1
}
[[ "$(incus config get "$trusted_host_ref" user.hacocoon.role --project hacocoon)" == "trusted-host" ]] || {
  echo "trusted haco-host ownership marker mismatch" >&2
  exit 1
}
[[ "$(incus config get "$trusted_host_ref" environment.HACO_CONTROL_SOCKET --project hacocoon)" == "$trusted_control_socket" ]] || {
  echo "trusted haco-host control environment mismatch" >&2
  exit 1
}
[[ "$(incus config get "$trusted_host_ref" environment.HACO_CLIENT_MODE --project hacocoon)" == "$trusted_client_mode" ]] || {
  echo "trusted haco-host controller-client mode mismatch" >&2
  exit 1
}
[[ "$(incus list "$trusted_host_ref" --project hacocoon --format csv -c s)" == "RUNNING" ]] || {
  echo "trusted haco-host is not running after first setup" >&2
  exit 1
}

for pair in \
  "type=proxy" \
  "bind=instance" \
  "listen=unix:$trusted_control_socket" \
  "connect=unix:$control_socket" \
  "mode=0600" \
  "uid=0" \
  "gid=0"; do
  key="${pair%%=*}"
  want="${pair#*=}"
  got="$(incus config device get "$trusted_host_ref" haco-control "$key" --project hacocoon)"
  [[ "$got" == "$want" ]] || {
    echo "trusted haco-host proxy $key mismatch: got '$got' want '$want'" >&2
    exit 1
  }
done

incus exec "$trusted_host_ref" --project hacocoon -- test -x /usr/local/bin/haco-host
incus exec "$trusted_host_ref" --project hacocoon -- test -x "$trusted_product_haco"
incus exec "$trusted_host_ref" --project hacocoon -- test ! -e /usr/local/bin/hacoq
notify_digest="$(sha256sum "$root/haco-notify" | awk '{print $1}')"
host_notify_digest="$(incus exec "$trusted_host_ref" --project hacocoon -- sha256sum /usr/local/bin/haco-notify | awk '{print $1}')"
[[ "$notify_digest" == "$host_notify_digest" ]] || {
  echo "trusted Host notification companion digest mismatch" >&2
  exit 1
}
[[ "$(incus exec "$trusted_host_ref" --project hacocoon -- stat -c '%a:%u:%g' /usr/local/bin/haco-notify)" == "755:0:0" ]] || {
  echo "trusted Host notification companion ownership mismatch" >&2
  exit 1
}


local_product_digest="$(sha256sum "$root/haco" | awk '{print $1}')"
guest_product_digest="$(incus exec "$trusted_host_ref" --project hacocoon -- sha256sum "$trusted_product_haco" | awk '{print $1}')"
[[ "$local_product_digest" == "$guest_product_digest" ]] || {
  echo "trusted haco-host product haco digest mismatch" >&2
  exit 1
}
local_client_digest="$(sha256sum "$root/haco-host" | awk '{print $1}')"
guest_client_digest="$(incus exec "$trusted_host_ref" --project hacocoon -- sha256sum "$trusted_client" | awk '{print $1}')"
[[ "$local_client_digest" == "$guest_client_digest" ]] || {
  echo "trusted haco-host client digest mismatch" >&2
  exit 1
}

# Product haco must mean the same thing inside trusted haco-host, including
# argument validation and controller-backed operations without legacy delegation.
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" --version >/dev/null
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" help >/dev/null
trusted_product_stderr="$root/trusted-product-stderr"
set +e
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" env >/dev/null 2>"$trusted_product_stderr"
trusted_product_exit=$?
set -e
[[ "$trusted_product_exit" == "2" ]] || {
  echo "trusted-host product haco accepted env without a subcommand" >&2
  exit 1
}
grep -Fxq '  haco env <command>' "$trusted_product_stderr" || {
  echo "trusted-host product haco did not show Environment usage" >&2
  cat "$trusted_product_stderr" >&2 || true
  exit 1
}

first_doctor="$(incus exec "$trusted_host_ref" --project hacocoon -- /usr/local/bin/haco-host doctor)"
grep -Fq "Hacocoon logical Host client" <<<"$first_doctor" || {
  echo "haco-host doctor did not identify the logical Host client" >&2
  exit 1
}
grep -Fq "controller: $trusted_control_socket" <<<"$first_doctor" || {
  echo "haco-host doctor did not use the projected controller socket" >&2
  exit 1
}
grep -Eq '^protocol-version: [0-9]+$' <<<"$first_doctor" || {
  echo "haco-host doctor did not complete the controller protocol round trip" >&2
  exit 1
}

# The shipped client-only companion exercises the canonical lifecycle API.
[[ "$(incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_client" env list --json)" == "[]" ]] || {
  echo "trusted-host haco-host env list did not use the empty controller state" >&2
  exit 1
}
# Guest setup must not initialize Physical Host state.
incus exec "$trusted_host_ref" --project hacocoon -- test ! -e /var/lib/hacocoon/state

# Re-entry must be idempotent and a stopped trusted host must be restarted with
# both required clients and controller-client mode still converged.
run_host_setup
incus stop "$trusted_host_ref" --project hacocoon
[[ "$(incus list "$trusted_host_ref" --project hacocoon --format csv -c s)" == "STOPPED" ]] || {
  echo "trusted haco-host did not stop for restart acceptance" >&2
  exit 1
}
run_host_setup
[[ "$(incus list "$trusted_host_ref" --project hacocoon --format csv -c s)" == "RUNNING" ]] || {
  echo "trusted haco-host was not restarted by setup" >&2
  exit 1
}
[[ "$(incus config get "$trusted_host_ref" environment.HACO_CLIENT_MODE --project hacocoon)" == "$trusted_client_mode" ]] || {
  echo "trusted haco-host client mode was not preserved after restart" >&2
  exit 1
}
incus exec "$trusted_host_ref" --project hacocoon -- /usr/local/bin/haco-host doctor >/dev/null
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" --version >/dev/null
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_client" env list --json >/dev/null

trusted_host_config="$root/trusted-host-config"
incus config show "$trusted_host_ref" --expanded --project hacocoon >"$trusted_host_config"
for forbidden in \
  "/var/lib/incus/unix.socket" \
  "/var/lib/incus/unix.socket.user"; do
  if grep -Fq "$forbidden" "$trusted_host_config"; then
    echo "trusted haco-host unexpectedly exposes Incus control socket: $forbidden" >&2
    exit 1
  fi
done

incus exec "$trusted_host_ref" --project hacocoon -- \
  "$trusted_client" env create --workspace "$workspace" "$client_environment" >/dev/null
client_created=1

client_list="$(incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_client" env list --json)"
grep -Fq "\"name\":\"$client_environment\"" <<<"$client_list" || {
  echo "trusted-host haco-host env list did not include controller-created Environment" >&2
  exit 1
}
client_status="$(incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_client" env status "$client_environment" --json)"
grep -Fq "\"name\":\"$client_environment\"" <<<"$client_status" || {
  echo "trusted-host haco-host env status returned wrong Environment" >&2
  exit 1
}
grep -Fq '"state":"running"' <<<"$client_status" || {
  echo "trusted-host haco-host env status did not report running state" >&2
  exit 1
}

# Exercise the product command through the trusted Host, retaining the same
# provider instance, lease and workspace across repeated start requests.
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" env stop "$client_environment"
stopped_status="$(incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" env status --json "$client_environment")"
grep -Fq '"state":"stopped"' <<<"$stopped_status"
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" env start "$client_environment"
incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" env start "$client_environment"
resumed_status="$(incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_product_haco" env status --json "$client_environment")"
grep -Fq '"state":"running"' <<<"$resumed_status"

client_read="$(incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_client" env exec "$client_environment" -- cat /workspace/host.txt)"
[[ "$client_read" == "from-host" ]] || {
  echo "trusted-host haco-host env exec read mismatch: $client_read" >&2
  exit 1
}

client_stdout="$root/client-stdout"
client_stderr="$root/client-stderr"
set +e
incus exec "$trusted_host_ref" --project hacocoon -- \
  "$trusted_client" env exec "$client_environment" -- sh -c "printf 'client-out'; printf 'client-err' >&2; exit 19" \
  >"$client_stdout" 2>"$client_stderr"
client_exit=$?
set -e
[[ "$client_exit" == "19" ]] || {
  echo "trusted-host haco-host env exec expected exit 19, got $client_exit" >&2
  exit 1
}
[[ "$(cat "$client_stdout")" == "client-out" ]] || {
  echo "trusted-host haco-host env exec stdout mismatch" >&2
  exit 1
}
grep -q "client-err" "$client_stderr" || {
  echo "trusted-host haco-host env exec stderr mismatch" >&2
  exit 1
}

incus exec "$trusted_host_ref" --project hacocoon -- "$trusted_client" env delete -f "$client_environment"
client_created=0
if incus info "$client_runtime_ref" --project hacocoon >/dev/null 2>&1; then
  echo "controller-created client Environment remained after trusted-host haco-host env delete" >&2
  exit 1
fi

"$haco_host" env create --workspace "$workspace" "$environment" >/dev/null
created=1

if incus config device list "$runtime_ref" --project hacocoon | grep -Fxq haco-control; then
  echo "ordinary Environment unexpectedly received the trusted controller proxy" >&2
  exit 1
fi
if [[ "$(incus config get "$runtime_ref" environment.HACO_CONTROL_SOCKET --project hacocoon 2>/dev/null || true)" == "$trusted_control_socket" ]]; then
  echo "ordinary Environment unexpectedly received the trusted controller endpoint" >&2
  exit 1
fi
if [[ "$(incus config get "$runtime_ref" environment.HACO_CLIENT_MODE --project hacocoon 2>/dev/null || true)" == "$trusted_client_mode" ]]; then
  echo "ordinary Environment unexpectedly received trusted controller-client mode" >&2
  exit 1
fi

read_back="$("$haco_host" env exec "$environment" -- cat /workspace/host.txt)"
[[ "$read_back" == "from-host" ]] || {
  echo "workspace host->environment read mismatch: $read_back" >&2
  exit 1
}

"$haco_host" env exec "$environment" -- sh -c "printf 'from-environment\\n' > /workspace/environment.txt"
[[ "$(cat "$workspace/environment.txt")" == "from-environment" ]] || {
  echo "workspace environment->host write mismatch" >&2
  exit 1
}

stdout_file="$root/stdout"
stderr_file="$root/stderr"
set +e
"$haco_host" env exec "$environment" -- sh -c "printf 'stdout-ok'; printf 'stderr-ok' >&2; exit 17" >"$stdout_file" 2>"$stderr_file"
exit_code=$?
set -e
[[ "$exit_code" == "17" ]] || {
  echo "expected remote exit 17, got $exit_code" >&2
  exit 1
}
[[ "$(cat "$stdout_file")" == "stdout-ok" ]] || {
  echo "stdout propagation mismatch" >&2
  exit 1
}
grep -q "stderr-ok" "$stderr_file" || {
  echo "stderr propagation mismatch" >&2
  exit 1
}

printf 'exit\n' | "$haco_host" env shell "$environment" >/dev/null

config_file="$root/incus-config"
incus config show "$runtime_ref" --expanded --project hacocoon >"$config_file"
grep -Fq "$workspace" "$config_file" || {
  echo "requested workspace is not mounted in Incus config" >&2
  exit 1
}
for forbidden in \
  "${HOME:-}/.ssh" \
  "${HOME:-}/.aws" \
  "${HOME:-}/.config/gh" \
  "/var/lib/incus/unix.socket" \
  "/var/lib/incus/unix.socket.user"; do
  [[ "$forbidden" == "/.ssh" || "$forbidden" == "/.aws" || "$forbidden" == "/.config/gh" ]] && continue
  if grep -Fq "$forbidden" "$config_file"; then
    echo "unexpected credential/authority exposure in Incus config: $forbidden" >&2
    exit 1
  fi
done

"$haco_host" env delete -f "$environment"
created=0

if incus info "$runtime_ref" --project hacocoon >/dev/null 2>&1; then
  echo "environment still exists after haco-host env delete" >&2
  exit 1
fi

if [[ -e "$HACO_ROOT/state/environments.json" ]] && grep -Fq "\"$environment\"" "$HACO_ROOT/state/environments.json"; then
  echo "environment metadata still exists after haco-host env delete" >&2
  exit 1
fi

echo "PASS: controller-owned haco setup and client-only trusted-host lifecycle + Incus E2E"
