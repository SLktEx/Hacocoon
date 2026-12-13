# Controller client transport

Pending approvals can be listed and decided through approval.pending / approval.decide on this management socket only. A decision response contains the actual capability receipt even when execution or audit failed; raw provider output is omitted. The read-only notification bridge and guest Git sockets do not expose these methods. See [pending approval review](pending-approval-review.md).

[**日本語**](controller-client-transport.ja.md) | English

Status: **partial**. The local Unix-domain protocol, Physical Host controller, trusted-host endpoint projection, client-only `haco-host`, typed Environment API and interactive streams are implemented. Product commands are listed in the [CLI reference](../reference/cli.md), including lifecycle, snapshots, transfer and execution in running Environments. PTY control framing and local client TCP forwarding are implemented; remote transport remains deferred.

## Summary

The product client exposes Base list/inspect and normal Environment create/delete.
`switch-base` is currently disabled without a scheduled return. SSH configuration uses creation-bound ProxyCommand targets over the existing UDS
byte-session and completion/cancellation mechanism. See [portless SSH](client-and-interactive-access.md). Optional `plugin.oci.store` manages
persistent OCI data through the trusted controller; it is never registered on
the Environment Git-only endpoint. `environment.create` can atomically reserve
an optional persistent resource with its Workspace. See the
[Persistent OCI Store contract](persistent-oci-store.md).

Product `haco` calls the existing controller for the [managed repository workflow](../guides/git-workflow.md). Its typed management API provides `repository.add`, `workspace.copy`, `environment.stop` and `git.connect/pending/decide`. These methods are available through the trusted management endpoint, not the Git-only Environment socket. See [implementation status](../IMPLEMENTATION_STATUS.md) for acceptance and [CLI reference](../reference/cli.md) for commands and options.

WSL may open the login shell before the enabled controller service has bound its socket. The login alias waits up to two minutes using read-only ping calls, retrying only transport unavailability. Protocol/operation rejection is not retried; the client never starts another controller or changes service state. This startup timeout does not limit the interactive session's lifetime.

Interactive completion must not wait for the user to close local stdin after the remote shell exits. The Incus adapter supplies a dedicated OS stdin pipe to the child process and owns its closure, while the controller closes the client connection after publishing process completion. Output is drained and the actual exit status is preserved. A Windows acceptance run found the previous socket-reader assignment blocked process completion after `exit`; component tests keep client input open through both successful and nonzero process exit. The WSL login alias also requires actual terminal file descriptors, so a character device such as `/dev/null` cannot start a trusted-host shell.

Hacocoon clients ask the trusted Physical Host controller to perform Environment and Host-authority operations instead of receiving direct Incus authority.

The local path is:

```text
client (`haco`, `haco-host`, future adapters)
  |
  | Hacocoon Unix-domain endpoint
  v
Physical Host haco-controller
  |
  | provider/backend boundary
  v
Incus or another Environment backend
```

Inside trusted `haco-host`, the client endpoint is projected as:

```text
trusted haco-host
  |
  | /var/lib/hacocoon-control.sock
  | Incus proxy device: haco-control
  v
Physical Host /run/hacocoon/control.sock
```

The extra local hop is intentional. Policy, approval, authoritative state, logging, and provider authority stay on the controller side.

## Trust boundary

`haco-host` is trusted, but it still does **not** receive the raw Incus daemon socket, `/var/lib/incus`, or the Physical Host Hacocoon state directory.

Normal Environments do not receive the Hacocoon control endpoint at all.

```text
ordinary Environment       X---- no haco-control device
trusted haco-host          -----> Hacocoon controller UDS
Physical Host controller   -----> Incus authority
```

The dedicated `haco-control` Incus proxy is reconciled only after the exact trusted-host ownership marker has been verified. An unexpected existing device or client endpoint configuration is rejected rather than silently replaced.

## Physical Host endpoint

The controller listens locally at:

```text
/run/hacocoon/control.sock
```

The supported WSL bootstrap runs `haco-controller` as a Physical Host systemd service. Its control socket is verified as `root:hacocoon`, mode `0660`, before the trusted Host is provisioned. Membership in this local group grants controller authority. The projected trusted-host socket below remains `root:root`, mode `0600`.

The controller does not require a localhost TCP listener. A future remote transport, if one is genuinely needed, should implement the same client boundary separately.

Development and tests may override the local path with `HACO_CONTROL_SOCKET`. Root-authority trusted-host reconciliation deliberately uses the fixed Physical Host endpoint instead of trusting an inherited override.

Startup and stale-socket handling fail closed when an existing path cannot be proven safe to reuse.

The listener disables Go's pathname-only automatic unlink and captures the bound
socket's file identity before setting permissions. Its first cleanup, including
permission-setup failure, removes the pathname only when it still has the captured
identity and file type. Missing, uninspectable and replaced paths are left alone;
underlying listener-close results are preserved. This protects stable replacements
after identity capture. Binding/capture, pathname-based permission setup and the
identity-check/unlink pair are not atomic against hostile directory writers. The
endpoint's parent must remain under trusted control; this cleanup rule does not
change parent permissions or stale-socket startup policy.

## Trusted `haco-host` endpoint

The trusted instance receives a single Incus `proxy` device named `haco-control` with the intended shape:

```text
type=proxy
bind=instance
listen=unix:/var/lib/hacocoon-control.sock
connect=unix:/run/hacocoon/control.sock
mode=0600
uid=0
gid=0
```

The instance also receives:

```text
environment.HACO_CONTROL_SOCKET=/var/lib/hacocoon-control.sock
environment.HACO_CLIENT_MODE=controller
```

The instance-side path intentionally lives outside `/run`: guest systemd commonly mounts runtime tmpfs state during boot, so a proxy listener that must exist independently of guest boot ordering uses a stable `/var/lib` path.

`haco setup` verifies the trusted-host ownership marker, reconciles the exact endpoint shape, starts the instance when needed, and provisions both `/usr/local/bin/haco-host` and the same-release general `/usr/local/bin/haco`. Provisioning is digest-checked and requires each Physical Host source binary to be an executable regular file owned by the invoking effective UID and not writable by group/other users. The installed binaries must converge to `0755 root:root`.

`HACO_CLIENT_MODE=controller` identifies the execution context; it is not an authorization credential. Product `haco` has no guest-local composition path. Authorization and Policy remain controller-side.

The supported WSL bootstrap then executes `haco-host doctor` inside the real trusted instance. Bootstrap fails before changing the user's automatic login shell if the round trip cannot reach the Physical Host controller.

## Host setup

Status: **implemented**; commit-bound packaged and real-Incus acceptance is recorded in [implementation status](../IMPLEMENTATION_STATUS.md).

`haco setup` invokes `system.setup` on the existing Physical Host controller from either client context. It prepares the owned host, storage, network and the two required client binaries. Plain setup accepts no resource-path parameters; companion paths are resolved next to the running controller executable. Both sources are validated before provider mutation. No legacy CLI, guest controller or caller-selected root command participates.

Only one setup executes at a time. The server bounds it to 15 minutes and the CLI to 16 minutes. Client cancellation closes the connection; the controller may still finish its bounded operation. Another request receives busy until that operation ends. An explicit retry reuses owned resources and verified clients. Failures retain data and never imply permission to reformat or delete. Setup reports resource preparation; the installer separately verifies the controller round trip and connectivity before completion. Use `haco doctor` for read-only inspection.

The controller owns setup failure logging and returns a selected error/next action without raw provider output. The client renders that failure; transport/protocol failures are logged at the client boundary. See [ADR 0006](../adr/0006-controller-owned-host-setup.md).


Explicit saved recipe options are described in [Host customization](trusted-host.md#saved-customization-recipes); they do not accept caller-selected controller commands or resource roots.

## Host diagnostics

Status: **implemented**; packaged acceptance of this command is tracked separately in implementation status. The controller release binary carries the same version, commit and build date as the product client. The Windows gate compares their complete build identities in both execution contexts; a development/default or stale controller identity cannot satisfy packaged acceptance.

`haco doctor` and `haco doctor --json` use the same `system.doctor` controller method on the Physical Host and inside trusted `haco-host`. Help/version remain standalone. The doctor response identifies the controller build and protocol and contains six ordered checks:

| Check | What is observed |
|---|---|
| runtime | Incus API availability and trusted management access |
| storage | The configured Btrfs pool and its configured mount policy |
| storage_mount | Read-only backing identity and live Btrfs policy; configured-but-unapplied policy is pending |
| trusted_host | Running owned host, explicit root/NIC, no inherited profiles, and the narrow controller endpoint/client mode |
| trusted_network | The owned bridge's configured DNS, DHCP, NAT, routing and firewall policy |
| trusted_connectivity | IPv4 DNS, a default route and HTTPS to the fixed public target github.com from the verified trusted host |

The controller's provider adapter performs the checks. The client neither invokes `hacoq`/Incus nor constructs guest-local state. The RPC takes no paths, commands, targets or repair options. It cannot create/start a host, initialize storage, reconcile a NIC/firewall, or change service state. A stopped host is a failed check; connectivity is skipped when host/network ownership or configuration fails.

Results use `ok`, `failed`, `skipped`, or `pending` (only for a verified live storage-policy mismatch). Exit 0 requires every check to pass; a failed/skipped/pending check returns a report and exit 1, while usage errors return 2. Transport/protocol failure returns exit 1 with no successful JSON report. Missing, duplicate, unknown or malformed check results are rejected. Diagnostic summaries distinguish verified predicates from failed checks. Every failed/skipped/pending check includes a short `action` (rendered as `Next:` in text); healthy checks never suggest a repair. Both fields are limited to 256 printable ASCII bytes. Raw backend/guest output and errors are not copied into the report. Fixed probe exit markers distinguish DNS, missing default route and HTTPS failure; a timeout or unknown exit remains an unspecified connectivity failure. Failure logging uses the shared logger on stderr, leaving stdout for the text/JSON result.

Cold WSL execution can precede the enabled controller socket. The CLI first waits up to two minutes using read-only ping, retrying only transport unavailability. It then requests diagnostics once; protocol/operation rejection and failed checks are not retried. The wait neither starts services nor repairs resources.

A running Incus instance can precede guest DNS/DHCP readiness. Before the external connectivity probe, the adapter waits up to five seconds for the existing DNS service to be active and a default IPv4 route to appear. This only observes local prerequisites; it does not start services or retry DNS/HTTPS. An unsuccessful wait reports network startup as unready instead of a DNS lookup failure. The external probe still runs once.

Inventory probes are bounded to five seconds, connectivity (startup plus probe) to ten seconds, the server operation to 40 seconds and the complete CLI operation to 165 seconds. Interrupt/cancellation closes the client connection. No automatic repair or privileged fallback occurs. The fixed external GET uses no Host credentials or caller input. The guest probe clears inherited environment variables and disables curl's user configuration; credentials/proxy options from the interactive shell or `.curlrc` are not imported.

A successful report is a point-in-time infrastructure check. The separate configured/live storage checks follow the [mount diagnostic contract](btrfs-storage-layout.md#read-only-mount-diagnostics). They do not prove actual compression ratio or COW efficiency. Trusted-host connectivity is not acceptance of Environment proxy-only egress, SSH, Workspace retention, or firewall behavior across future reload/startup orders. The retained `haco-host doctor` is still a ping-only migration diagnostic.

## Protocol boundary

Each connection starts with a versioned, size-bounded JSON envelope. Requests identify a method and whether the connection transitions into a bidirectional stream.

Protocol mismatch is explicit and never falls back to direct Incus access. The controller also bounds concurrently accepted connections.

Each `Server.Serve` invocation owns the transports accepted from its listener.
Before returning on cancellation, listener closure or an accept error, it closes
its outstanding transports and stops its listener-cancellation watcher. Other
listeners on the same server remain independent. The shared 256-connection limit
counts connection handlers until they actually return, including handlers still
running after transport closure. Shutdown closure can race a handler's normal
connection closure; connection implementations must honor `net.Conn`'s concurrent
call and I/O interruption contract. Shutdown relies on their `Close` returning.

This is transport teardown, not a wait for arbitrary operations to finish. Handler
contexts retain the caller's cancellation semantics; a client disconnect alone
does not cancel bounded setup or release its exclusion. Forced shutdown can
interrupt responses and streams. EOF does not establish operation success: the
existing session completion and application-specific final receipts still apply.

The typed Environment API currently includes:

- create;
- list;
- status;
- bounded exec;
- interactive shell stream;
- delete;
- controller ping/doctor diagnostics.

Both `haco` and the client-only `haco-host` companion use this API without direct Incus authority. Their supported command surfaces are listed in the [CLI reference](../reference/cli.md).

## General `haco` client namespace

Product `haco` is the common user entry point on the WSL Physical Host and inside trusted `haco-host`. Its help/version commands are standalone; setup, diagnostics, repository/Workspace/Environment management, Git approval and the WSL login alias call the controller directly. It does not delegate to `hacoq`; unimplemented commands, including `haco host ensure` and `haco host shell`, fail explicitly.

The installer invokes `haco setup` through the existing controller. The legacy CLI and its private orchestration were removed in [ADR 0107](../adr/0107-responsibility-layout-and-cli-retirement.md).

## `haco-host` transition surface

The packaged client-only binary currently exposes:

```text
haco-host env list
haco-host env create --workspace <path> <environment>
haco-host env status <environment>
haco-host env exec <environment> -- <command...>
haco-host env shell <environment>
haco-host env delete [-f] <environment>
haco-host doctor
```

The `haco-host env ...` surface remains useful during migration, but ordinary Environment lifecycle belongs to general `haco` UX. Long-term `haco-host` commands should focus on operations whose execution domain is the trusted logical Host itself, such as trusted tooling, credential brokering, OCI/runtime administration, and Windows/WSL integration.

`env create --workspace` uses the controller-side Workspace source contract: external paths remain supported, while `managed:<id>` resolves a registered independent volume through `WorkspaceProvider`. The registered upstream repository lives in the trusted logical Host; its metadata and provider ownership remain with the controller.

## Streaming

The stream handshake validates the request before acknowledging success where possible, then carries bidirectional bytes over the same Unix-domain transport.

Current uses include interactive shells, framed non-interactive stdin/stdout/stderr
with exit metadata, and TCP byte relays. Managed process and byte-relay sessions
require a completion identity in the handshake. If the peer omits it, the client
closes the connection and reports a protocol error; EOF alone is not process
completion. Update pre-1.0 clients and controllers together. See
[the compatibility decision](../adr/0107-responsibility-layout-and-cli-retirement.md#boundaries-retained).

Environment shell execution uses only the caller-supplied stream path through
Workspace, the provider router and the Incus adapter. Providers without that
optional capability return unsupported. The unused direct-stdio shell entry
points and adapter-owned standard streams are removed; no CLI or wire method
changes. Shell preparation rejects invalid names before catalog access. See
[the retirement decision](../adr/0107-responsibility-layout-and-cli-retirement.md#boundaries-retained).

On Linux/WSL, the shared terminal bridge owns a separate input descriptor for
file-backed pipes and terminals. Remote EOF, output failure or
cancellation restores the terminal, closes that descriptor and joins its input
copier before returning. The caller's descriptor stays open and its file-status
flags stay unchanged.
Pipes and terminals are reopened through their pinned `/proc/self/fd` identity
without acquiring a controlling terminal; terminal device identity is checked
separately. PTY masters are refused because reopening allocates a different
terminal. Unavailable or unpollable reopenings fail explicitly.
Reopening also checks the underlying inode's read permission, so an inherited
descriptor may be refused after a credential change. Regular files (including
their read offsets), arbitrary caller-owned readers, sockets, non-terminal
devices and other platforms retain their existing input semantics. Interrupting
a blocking read remains the caller's responsibility; closing a non-pollable file
cannot stop a stalled filesystem read.

Raw streams remain for methods that define their own result/event framing, such
as setup progress and transfer. Their transport supplies bytes and EOF; each
application protocol owns its completion checks.

`Session` is not introduced as a new public domain concept; the stream is an implementation detail for an Execution or client connection.

### Interactive terminal dimensions

The Host-shell request accepts optional `display_language`, limited to empty,
`en` or `ja` before Host preparation. The client resolves its presentation language
and the adapter forwards only `HACO_UI_LANGUAGE` to this Host session. No arbitrary
environment or OS locale is forwarded; Environment shell requests have no language
field. See [ADR 0079](../adr/0079-host-presentation-language.md).

Status: **implemented; installed Incus/Windows/WSL acceptance pending**.

Host and Environment shell clients send their initial terminal columns/rows in
the shell request. A session with valid nonzero dimensions negotiates
`terminal_resize` in the handshake. Subsequent dimensions use the bounded
`_control.session.resize` RPC and the existing random session identity. Resize
data never shares the process stdin byte stream. Both dimensions must be within
1–10000; updates coalesce to the latest size, and completed/unknown sessions
reject controls. No additional management endpoint or Incus authority is exposed.

The shared terminal bridge observes Linux `SIGWINCH` (including WSL); native
clients on other platforms sample console size and send only changes. The Linux
Incus adapter gives `incus exec` a private raw PTY with the initial dimensions.
Updating that PTY triggers Incus's existing resize forwarding. Incus retains its
normal configuration, project selection and guest PTY implementation. Typed
Ctrl-C/Ctrl-D remain input bytes. A disconnected interactive client terminates
its local Incus process; final output and exit status are drained on normal exit.

Older peers without the negotiated capability retain their existing stream
behavior. Non-TTY input supplies no dimensions and keeps the pipe path. No
terminal defaults are guessed from a controller service's environment.

Component tests cover both shell service routes, bounded/coalesced controls,
byte preservation, actual PTY dimensions and resize signals, long readline
editing, process exit, disconnect and caller terminal restoration. Installed
acceptance must additionally exercise ordinary WSL login and each supported
Host/Environment shell entry, including window resizing and a full-screen TUI.

## Performance

The baseline is ordinary buffered Go forwarding over Unix domain sockets. The controller hop is retained even for local calls because centralized authority is more valuable than eliminating one local IPC hop.

An opt-in generated 100 GiB-class benchmark exists to measure the baseline without committing a giant fixture. FD passing, `splice(2)`, buffer pooling, or other reduced-copy techniques should be added only when measurements justify them.

## Current acceptance

Repository tests and the maintained real-Incus gate cover the following contracts. The setup/client-only gate passed on `b71f88e`; subsequent product changes need their own acceptance:

- local request/response over UDS without TCP;
- bounded envelopes and connection concurrency;
- explicit protocol errors and cancellation;
- half-close behavior;
- typed Environment lifecycle calls through the controller;
- interactive shell streaming;
- trusted `haco-host` ownership reconciliation;
- exact `haco-control` proxy reconciliation and mismatch refusal;
- `haco-host` and general `haco` binary provisioning with digest/idempotency checks;
- explicit controller-client mode and refusal of unexpected mode drift;
- real trusted-instance `haco-host doctor` round trip to the Physical Host controller;
- stopped/restarted trusted Host regaining controller access;
- production-provisioned `haco-host env` create/list/status/exec/delete from inside the real trusted Host through the Physical Host controller;
- absence of legacy guest `hacoq` after fresh setup;
- guest command exit-status/stdout/stderr propagation through the client-only companion;
- absence of raw Incus control-socket exposure;
- absence of the trusted controller endpoint and client-mode marker on ordinary Environments.

Still planned:

- classify and migrate the remaining appropriate `haco` commands onto the controller client interface;
- remove or explicitly deprecate compatibility aliases once their replacements are established;
- move trusted Host-local tooling into the long-term `haco-host` namespaces;
- remote transport only if a real use case requires it;
- FD passing/zero-copy only if profiling demonstrates a worthwhile benefit.

## Environment execution and cancellation

`environment.process` serves both `haco exec` and `haco env exec`. It selects an
existing running Environment, validates generation and Workspace ownership, and
holds the canonical lifecycle lock until execution ends. Stopped Environments
fail without automatic start. Disconnect cancels the command; it does not stop
or delete the Environment.

For work whose lifetime must outlast the calling CLI, a guest administrator can
use the existing [managed Docker detached path](persistent-oci-store.md#detached-workload-caller-lifetime).
Subsequent calls observe the exact container and recover its output. Canceling a
Docker wait caller and stopping that container are separate operations. The native
fixture uses a short ready/release handshake; it does not establish a detached
duration over 150 seconds or AI inference, and adds no job API or automatic resume.

Once execution starts, observed local cancellation takes CLI exit-code 130
precedence over a racing transport error or process result. Without local
cancellation, the command retains its process exit status and ordinary errors.

The maintained real-Incus fixture observes the launched shell's PID and Linux
starttime before it replaces itself with `sleep`. Cancellation must return 130
and remove that exact execution identity within the existing shared 30-second
budget, before any Environment stop or cleanup. Ordinary `haco exec` checks
absence (including PID reuse); an unreaped zombie is still present, and unknown
observations fail. The unchanged Environment record, running status and guest
PID1 starttime distinguish cancellation from stop/restart. This does not claim
that `sleep` had already entered or that arbitrary descendants were reaped.
Fixture unit tests alone do not establish real-Incus acceptance; see the
[commit-bound native result](../status/acceptance-evidence.md#environment-exec-cancellation).
Cleanup rechecks the saved creation record and retains unknown or changed targets;
this is a point-in-time check, since the name-based CLI has no atomic
compare-and-delete operation. Cleanup failure preserves the original failed observation.

On the existing disposable GitHub-hosted Incus test host,
`python3 tools/test_environment_exec.py PRODUCT IMAGE --duration-seconds 900`
adds a quiet wall-clock execution check to that same fixture. Replace `PRODUCT`
with the built `haco` path and `IMAGE` with its prepared development Image.
The check requires the full requested duration, exact output and guest exit 7,
then verifies the retained Environment before the normal cancellation and cleanup
checks. Use 1800 or 3600 for longer observations; 0 (the default) skips this
optional check. The shared `tools/ci-incus-storage-cli.sh test [SECONDS [ENVIRONMENTS]]` entry
defaults to 300 seconds. Only the `incus-storage-cli` job selects 900 seconds,
within its unchanged 25-minute job limit; the six other users retain 300 seconds.
Cancellation and cleanup checks and their limits are unchanged. A configured
duration does not establish acceptance; see the
[recorded native result](../status/acceptance-evidence.md#persistent-exec-duration).
The fixture accepts up to 86400 seconds, independently of the
caller's CI/runtime budget. It creates and removes only its own disposable
Environments under the existing ownership checks. This is an offline command
probe; Codex inference and a user's Windows/WSL installation require separate
acceptance.

The same fixture subsequently expands through one, two and four independent
Environments using `open --new` and ordinary `exec -i`. Each command writes a
different value to the same relative Workspace filename and waits for input;
none is released until every selected command has returned its exact readiness receipt.
The optional `--parallel-environments 10` or `20` continues through ten and
twenty, respectively, without releasing the earlier commands. Other values are
rejected before accessing the product. The shared shell entry's second optional
argument selects the same count; only `incus-host-tooling` selects `test 300 20`.
The other six jobs retain the default four Environments. It requires the selected
number of overlapping commands, exit 17, distinct Workspace/runtime
identities, retained data after stop/start, unchanged baseline records and owned
cleanup. Four Environments share a three-minute observation budget; ten share
ten minutes and twenty share fifteen minutes. Child cleanup
shares 30 seconds before kill and 10 seconds for collection, followed by a separate
Environment-cleanup reserve of 90 seconds, five minutes or ten minutes for the
respective counts. The existing command helper can still use
its bounded local-process cleanup after an invocation timeout; no outer CI limit
changes. Expansion stops with a failed check below a 2 GiB whole-host available
memory reserve. Fixed JSON observations distinguish fixture Environment count,
complete inventory count and command count, and report create/start/stop timings
and whole-host memory. These are offline commands with zero Codex inference;
they do not measure per-Environment RAM/CPU, disk savings, Git branch handover,
large builds, AI capacity or 100-environment scalability. Native acceptance for
each selected count requires an actual
passing run; adding the fixture or passing its observation unit tests is insufficient.

## Daily Environment inspection

Status: **implemented CLI slice**. `haco env list` shows the registered Environment
name, Workspace and Base in a readable table; `--json` returns the typed list for
scripts. It does not imply a current runtime state from registration alone.
`haco env status <name>` queries runtime state. Both human-readable displays escape
terminal control characters in external metadata. Empty state includes the create
command; populated state routes to `haco open <name>` and status inspection.

## Environment diagnostics

Status: **implemented local-prerequisite slice; installed acceptance passed at d4aef8d**.

`haco doctor [--json] <environment>` reads the selected Environment's Workspace,
runtime state and client connections through the existing controller. It checks
the /workspace directory and managed DNS service/resolver configuration. When an
SSH connection exists, it also checks ssh.service. Each guest probe has a fixed
read-only command; the complete target inspection is bounded to 20 seconds.
Stopped Environments remain stopped, with dependent checks reported skipped.

The response omits host public keys and suggested connection commands. Arbitrary
guest stdout/stderr and backend errors are not rendered. Failed local checks
return exit 1 with a next action; they are not repaired. A successful report
proves only these local prerequisites: external DNS, egress Policy, actual
desktop reachability and browser rendering require separate acceptance.
The existing no-target Host diagnostic behavior and six checks remain unchanged.

The optional guest AWS operation endpoint shares the guarded Standard HTTP listener,
not the management socket. It accepts only list/get requests and uses trusted source
creation identity. Approval/configuration/lifecycle methods remain inaccessible.
See [AWS operations](aws-operations.md#guest-request-boundary).

## Environment export stream

The management controller registers `environment.export` on Linux. It accepts a
stopped source name, never a client-selected Host path, and streams an already
verified bundle with bounded canonical frames and an explicit count/digest
completion. Disconnect cancels work; canonical cleanup preserves uncertain
ownership. See [Environment export](environment-transfer.md#commands).

The internal `storage.reclaim-linux` method is registered only on this management
endpoint. It requires the exact installed WSL identity and returns explicit
per-stage observations, including operation failure. It grants no Windows disk
authority; see [Linux reclamation](storage-reclamation.md#ownership-and-linux-stages).

The reclamation management surface also provides read-only `storage.reclamation-target`
for discovery of this installed controller's bounded WSL identity. No caller-selected
target or raw backend error crosses that response; it grants no Windows mutation
authority. See [target discovery](storage-reclamation.md#windows-enrollment-and-file-identity).

## Host setup observation

`system.setup.progress` is a bounded JSON event stream on the existing privileged
management socket only. It shares one exclusion with `system.setup` and invokes
the same service. Each observation contains fixed stage/state/reason, duration
and a controller-generated correlation ID. Completion requires a final frame;
EOF is not success. The CLI does not fall back to another mutation. Disconnect
retains server-side lifecycle ownership until the bounded operation returns.
There is no guest endpoint registration or new management authority. See
[setup diagnostics](trusted-host.md#setup-progress-and-failure-diagnostics).

## Environment process streams

The stream carries bounded stdin/stdout/stderr, explicit EOF/credit and a required
exit receipt. `-i` selects stdin, `-t` selects a PTY, and `-it` combines them;
`-w` selects the guest working directory. Shared terminal sizing/restoration and
provider process contracts remain; no Incus management authority reaches guests.
The old public temporary-execution RPCs are removed. See
[creation semantics](environment-creation.md).

## Client TCP listeners

Status: **implemented candidate** for Linux clients using the private UDS.
`haco env tunnel --target-port 8080 demo` listens locally on native Linux and
automatically uses the installed Windows companion from WSL/trusted Host entry.
Each TCP connection travels through a controller byte session.
The output gives the local address and next action. `--listen` defaults to
`127.0.0.1:0` (automatic port), `--address` to Env-local `127.0.0.1`, and
`--duration` to `1h` (range `1s`–`1h`). Explicit numeric loopback IPv4/IPv6 is
supported; hostnames, zones, mapped IPv6 and non-loopback destinations are refused.
Ctrl+C or expiry closes the listener and active connections. Sixteen concurrent
connections are supported; excess connections close without opening an upstream.

`environment.forward.prepare` returns a creation-bound selection, and
`environment.forward.stream` opens it after checking ready metadata, the active
lease, runtime state and exact provider identity. Neither method is registered
on a guest endpoint. This management operation uses existing private-socket
authority, independently of guest-originated network Capability permissions.
The adapter pins the target namespace instead of reusing an Env address.
The controller opens sockets inside the owned stream callback, reports readiness
before application bytes, and provides an independent final session result.
Half-close propagates immediately; completion is waited after both directions
finish. Closing early sends `_control.session.cancel` on the private management
endpoint and waits up to six seconds for acknowledgement after stream cleanup.
Failure and cancellation close sockets and join copy workers. If the controller
is unreachable, cleanup cannot be confirmed; its one-hour deadline bounds the
remaining stream. An EOF-ignoring target cannot block acknowledged cancellation.

No persistent Incus forwarding device is created; the existing `env forward`
and SSH/preview lifecycle remain available. The native Windows companion below
implements the Windows listener candidate; installed results are scoped in the
[commit-bound acceptance evidence](../status/acceptance-evidence.md#incus-key-download).
A native Linux trusted-Host client listens inside that Host. Supported shell
clients use managed streams, and the unused direct-stdio Environment shell chain
is removed; see [ADR 0107](../adr/0107-responsibility-layout-and-cli-retirement.md#boundaries-retained).
Forwarding follows [ADR 0091](../adr/0091-client-stream-forwarding.md).

## Windows process transport

Status: **partial development candidate**. `internal/platform/wsl/launch` constructs the
fixed hidden `System32\wsl.exe` invocation for the selected local distribution.
The controller transport uses its validated arguments and minimal
environment. Consolidation with notification review remains separate. `haco _control-stdio` connects only to the fixed Physical Host UDS,
ignoring inherited endpoint overrides. Ordinary WSL identity and socket access
checks remain required; no root switch, guest management projection or TCP
management listener is added. Typed clients accept this dialer for both operation
and separate session-control connections.

Process pipes use bounded data and explicit half-close frames; raw pipe EOF is
abrupt transport loss. Each frame has a one-byte kind and four-byte big-endian
length: data kind `0x10`, length 1–32768; EOF kind `0x11`, length zero. Unknown,
oversized, truncated or post-EOF frames abort. Deadlines abort the connection;
resetting a deadline does not race a stale timer into closing a later operation.
Cancellation closes owned pipes and reaps the exact child, while explicit pipe
ownership prevents process exit from truncating buffered response data. The
bridge's dial is bounded to ten seconds and its lifetime to one hour.

Native Windows-to-WSL fixture byte delivery is verified separately from installed
product acceptance. The public Windows listener companion and installer placement
and automatic delegation from WSL `haco env tunnel` are **implemented candidates**. The internal stdio entry is not an additional user CLI. See [ADR 0092](../adr/0092-wsl-process-transport.md).

## Native Windows tunnel client

`haco-tunnel.exe --distribution <WSL name> --target-port <port> [options] <env>`
places the listener in Windows and uses the fixed WSL controller dialer. The
required distribution selector precedes tunnel options. The same client command
owns parsing, target preparation, the 16-connection bound, half-close, one-hour
maximum and cancellation for Linux and Windows. The helper has no Incus calls,
management listener, root fallback or credential import. Help uses the common
English/Japanese vertical option renderer and succeeds without controller access.
On failure it directs the user to the selected WSL's `haco doctor` and application.

The installer permanently places the matching amd64/arm64 client and prints its
absolute help command. No user PATH mutation is required. `haco-wsl.exe` keeps
its installation/reclamation responsibilities. See [installer ownership](installer.md#windows-client-placement).
The explicit companion entry remains available. Ordinary WSL `haco env tunnel`
selects its installed Windows client automatically. The installed Windows/WSL/Incus
tunnel journey passed at `1054688e`; see the
[scoped acceptance record](../status/acceptance-evidence.md#incus-key-download).
Broader platform acceptance and earlier unresolved failures remain separate.

## Automatic Windows tunnel entry

Status: **implemented candidate**. WSL hints select the desktop route, not
permission. The CLI first prepares the exact Env incarnation, discovers the
controller's read-only WSL registration/installation identity, and resolves the
installer-owned per-user companion. Native Linux keeps its local listener.
Missing interop, companion or ownership fails with bilingual next-action guidance;
there is no fallback listener in another namespace.

A bounded private request contains the prepared target, loopback listener,
language and original absolute deadline. It contains no command text, credentials
or provider route. The native helper selects `wsl.exe --distribution-id` and
checks the saved installation nonce and current exact Env selection before
listening. Every subsequent upstream retains controller generation/lease checks.
The manual `--distribution` entry continues to use an explicit user selection.

The request is four-byte big-endian length plus at most 8192 JSON bytes, with
strict fields and a ten-second read deadline. No subsequent requests are allowed.
The parent's open input pipe is a lifetime lease: EOF cancels the listener and
upstreams; extra bytes fail. The parent's cancellation closes that pipe, waits
for child completion, and kills only that child after ten seconds if necessary.
The Linux interop child is outside the foreground terminal process group, so
Ctrl+C reaches the owning CLI and cancellation uses that pipe lease. It remains
a directly waited child; nonzero child failures are not rewritten as success.
The original deadline is not restarted on delegation. Output and diagnostics
remain separate. Native Windows component acceptance is distinct from the
ordinary installed journey in `test/e2e/windows/tunnel.py`.
See [ADR 0093](../adr/0093-windows-tunnel-delegation.md).

Private notification review and the fixed Windows stdio bridge use the same
read-only controller readiness wait as login before reading a review request or
forwarding client bytes. WSL process startup does not prove the controller socket
exists. Only transport-unavailable ping is retried; rejection and actual operations
are not replayed. Parent cancellation still terminates the exact private child.

The installed forwarding fixture starts its application's 40-second accept wait
only after client-listener readiness (and native Windows ownership observation).
A private fixture-input byte arms the application within a separate 180-second
startup bound; missing input, EOF and incomplete exchanges fail. Product tunnel
lifetimes, application exchange assertions and cancellation checks are unchanged.

## Repository registration progress

`repository.add` is a management-only stream with bounded progress frames and a
required final receipt. It registers a remote without a branch. CLI diagnostics
go to stderr, including with `--json`; stdout contains only the final result.
Disconnect cancels the service request, including silent Git work. The Incus
adapter forwards interruption to the trusted agent. Failed creation retains
ownership for recovery. See [Git semantics](git-and-github-capability.md).
