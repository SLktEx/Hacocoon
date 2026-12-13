# Logging

[**日本語**](logging.ja.md) | English

Hacocoon uses structured logging for operational diagnosis across Core, providers, networking, storage, plugins, and CI/E2E. Logging is observability infrastructure: it must make failures attributable without weakening Hacocoon's credential and trust boundaries.

## Principles

1. Log meaningful operations and state transitions, not a narration of every implementation detail.
2. Prefer structured attributes over embedding searchable state only in free-form messages.
3. A normal failure must be understandable at INFO/WARN/ERROR without requiring DEBUG.
4. DEBUG may add implementation detail, but it follows exactly the same secret-handling rules.
5. Logging must not change the outcome of an operation.
6. A failed operation is normally logged as ERROR once, at the boundary that owns/reports the operation. Lower layers return or wrap the error and may emit DEBUG diagnostics instead of duplicating ERROR entries.

## Levels

Hacocoon uses the standard `log/slog` levels:

- `DEBUG`: detailed diagnostics such as sanitized Host commands, retries, provider/backend steps, and internal state transitions.
- `INFO`: meaningful lifecycle events such as Environment create/exec/delete start and completion.
- `WARN`: degraded or fallback behavior where the requested operation can still continue.
- `ERROR`: the requested operation cannot complete successfully.

The default level is `INFO`.

Current executable configuration is environment-based:

```bash
HACO_LOG_LEVEL=debug haco doctor
HACO_LOG_FORMAT=json HACO_LOG_LEVEL=debug haco env create --workspace /work demo
```

`haco`, `haco-vscode`, `haco-wsl`, `haco-agent-host`, and `haco-notify` use the same configuration. Supported formats are `text` (default) and `json`. Logs are written to stderr so command output on stdout remains machine-consumable. Configuration applies to that process; client environment variables do not reconfigure an already running controller.

## Stable structured fields

Use an existing field name when it describes the value. Do not invent package-specific synonyms for the same concept.

| Field | Meaning |
|---|---|
| `component` | subsystem such as `core`, `incus`, `network`, `storage`, `git`, `oci`, `proxy`, or `host` |
| `operation` | stable operation name such as `create_environment` |
| `environment_id` | Hacocoon Environment identity |
| `runtime_ref` | provider/backend runtime reference when safe and useful |
| `backend` | selected provider/backend when needed for disambiguation |
| `duration_ms` | elapsed wall-clock time for the operation |
| `attempt` | retry/attempt number when retry behavior exists |
| `request_id` | stable request/capability correlation identity |
| `error` | sanitized error at the layer that owns the failure report |
| `exit_code` | child/Environment command exit code where relevant |
| `target_host` / `target_port` | normalized egress target, never a full URL/path/query |

Prefer stable identifiers over arbitrary object dumps, full filesystem structures, or unbounded provider output.

## Logger ownership and propagation

The executable entrypoint configures the process root logger. Internal packages do not create unrelated global loggers.

Operation-specific attributes are propagated through `context.Context`. A lower layer derives its logger from that context and adds its own `component` or other stable fields. This keeps one operation correlated across Core and the provider/Host command path without introducing a logging dependency into domain contracts.

```text
root logger
  -> operation context
      -> core
          -> incus / network / storage / git / oci / proxy / host
```

## Secrets and sensitive data

Secrets must never be written to logs at any level, including DEBUG.

This includes, but is not limited to:

- passwords and passphrases;
- access, refresh, bearer, approval, or session tokens;
- Git credentials and credential-helper output;
- SSH private keys;
- API keys;
- cookies;
- `Authorization` and `Proxy-Authorization` values;
- proxy credentials;
- credential-bearing URLs;
- environment variables or configuration values containing secrets.

Do not log complete HTTP headers, complete process environments, arbitrary configuration objects, request/response bodies, or raw child stdout/stderr merely for convenience.

Hacocoon's shared logging handler performs defense-in-depth redaction of known secret-shaped values. That redaction is not permission to pass arbitrary sensitive objects to the logger. Call sites must still select safe fields deliberately.

When uncertain whether a value is safe to log, omit it.

## Host command logging

Trusted Host commands may be logged at DEBUG when they materially help diagnosis. The shared Host runner:

- logs the executable and sanitized argv;
- classifies common commands into `incus`, `network`, `storage`, `git`, `oci`, or `host` components;
- records duration and exit code;
- does not automatically log captured stdout or stderr.

Never add a raw command-line log alongside the sanitized form. Arguments that may carry credentials must be omitted or redacted before emission.

## Errors

Initial default-Image setup reports the fixed stages `default_image_read`,
`default_image_project`, `default_image_resolve`, `default_image_copy`, `default_image_build` and
`default_image_write` through the existing setup progress stream and controller
logger. They distinguish preference reading, project reconciliation, Image
resolution/copy and preference persistence. An existing default skips acquisition
and writing. Events contain only the existing stage/state/reason/duration fields
and request correlation; they add no raw errors, commands, URLs, Image references
or catalog values. The controller remains the sole setup ERROR owner. Observation
preserves operation order, cancellation handling and error causes, without retry,
repair or cleanup. These stages do not identify the cause of earlier failures
whose substep evidence was not retained.

For a failed initial Image build, that same owning ERROR includes the allowlisted
`initial_image_phase` and `initial_image_reason`, numeric `exit_code` (-1 when
unobserved), `stdout_bytes`/`stderr_bytes` and truncation booleans. Phases distinguish
receipt handling, preparation, build, result validation, publication and cleanup;
reasons distinguish missing/malformed/truncated output, nonzero exit, cancellation
and unconfirmed state. A validated typed build result may add fixed `build_stage`
and `build_state`. The private initialization receipt retains this same diagnostic
projection. It contains no output bodies, raw errors, arguments or environments,
and grants no retry or recovery authority. Existing CI failure diagnostics may
project these validated fields before fixture cleanup; they preserve the original
failure and never expose the full receipt or arbitrary child output.

The initial-receipt observer accepts only the fixed `installed` or `incus-fixture`
location, not a file path or an environment-variable override. Installed mode walks
`/var/lib/hacocoon/initial-image/result.json`; fixture mode walks the fixed
`haco-root/initial-image/result.json` beneath the existing private fixture working
directory. Each directory is opened without following links, checked for the
current owner and forbidden write permissions, and used as the descriptor for the
next component. The fixture anchor and receipt directory must be private. The
single-link private regular receipt is opened without following links or blocking
on a FIFO, and at most 64 KiB is accepted. These reads never create or repair state.

After setup failure, the existing CI observer can additionally inspect the one
Packer receipt named by that private initialization record. It verifies the
trusted Host role and recorded incarnation before and after reading, and accepts
only a private, single-link regular receipt in the exact build directory. The
projection contains fixed receipt/build/import states, a fixed import error
category, and booleans for a returned revision/builder. Identities, names, paths,
digests, raw errors and output bodies are omitted. The import request marker is
durable intent, not proof that the controller received it. Missing or malformed
observations never authorize replay or establish success.

Only a `failed` Packer receipt at stage `init` adds the fixed `init_error`:
`plugin-rate-limit`, `plugin-version-unavailable` or `unclassified`. The reader
matches the same specific [Packer 1.16.0 messages](https://github.com/hashicorp/packer/blob/v1.16.0/packer/plugin-getter/plugins.go)
as the existing native fixture, from a complete, validated execution record with
at most 16 KiB per stream. Missing, malformed, truncated, oversized, conflicting
or unknown output stays unclassified; a generic HTTP 403 does not establish rate
limiting. Both receiving boundaries validate this enum and its failed/init scope.
No output text leaves the reader, and observation writes no state. This improves the next observation without
establishing the cause of historical failures or authorizing retry, plugin
installation, build replay, cleanup or a changed deadline.

Incus observations wait at most ten seconds per fixed command. The Windows fresh
installer failure path first observes the running distribution list, then runs
the same reader only for its newly owned, already-running distribution, with a
60-second observation timeout. It performs no login, setup, restart or repair.
The running-list check is a point-in-time observation, not an atomic WSL
no-start guarantee if the distribution stops before the read command enters it.
Command captures use private temporary files and bounded reads; accepted
documents are at most 8 KiB. These are read/acceptance bounds, not hard limits on
all temporary capture writes. The original installation failure survives observer
and output errors. This observer does not copy the controller journal or full
receipt into public logs.

The Windows tunnel's owned companion reports process failures once with
`operation=windows_tunnel_companion`, fixed `stage` (pipe/start/prepare/wait),
fixed `reason` (other/wait_delay/exit/signaled/timeout/canceled/pipe_closed),
`context_state` (active/timeout/canceled) and `duration_ms`. It never records the
raw error, executable path, arguments or subprocess output. Observation does not
change exit handling, cancellation or the bounded child-stop fallback.

Do not log the same failure at every call layer.

Preferred flow:

```text
provider/Host layer -> return/wrap error + optional DEBUG diagnostic
Core operation boundary -> ERROR once with operation/environment/duration
CLI -> render the returned error for the user
```

An error that is retried, converted to fallback behavior, or otherwise handled is not automatically an ERROR event. If fallback materially changes behavior, WARN is appropriate.

Error values themselves can contain untrusted backend text. The shared logger redacts common credential patterns, but callers should avoid constructing errors that include secrets in the first place.

## Duration and external operations

Record `duration_ms` for operations where latency helps distinguish failure modes, especially:

- Environment create/exec/delete;
- Incus lifecycle operations;
- image acquisition and Base builds;
- network/storage initialization;
- Git fetch/push;
- cleanup and recovery.

Do not add high-cardinality timing logs for trivial in-memory helpers.

## CI and E2E

CI logs should make it possible to distinguish at least:

1. runner/setup failure;
2. Incus substrate failure;
3. Hacocoon provider/backend integration failure;
4. Core Environment lifecycle failure;
5. networking/proxy/DNS failure;
6. storage or optional plugin failure.

JSON output is available for automation, but tests must not depend on the human-readable text format. Specialized CI diagnostic artifacts remain useful and are not replaced by application logging.

Enabling DEBUG in CI must not weaken redaction or secret handling.

## Rootfs storage measurement receipts

The Snapshot aggregate E2E's `storage_measurement` receipt is test-only, not a
new production logger. `fixture=snapshot-rootfs-image-lifecycle`, `phase` and
`area` use fixed labels. `identity_sha256` hashes the verified project, pool and
typed runtime/owner or Image identity; it never emits the underlying ownership
record. `bytes` contains typed `rootfs`, `payload`, `payload_sha256` and, for
the archive interval, fixed-role `payload_files` objects: the byte counters defined in the
[measurement contract](../design/btrfs-storage-layout.md#rootfs-capture-and-ordinary-image-reuse-measurement)
and hashes of the fixed, bounded fixture files.

Metadata records selected tool/substrate versions, `image_fingerprint` and
`origin=snapshot-generated-image`. Pool receipts retain the fixed
`pool_scope=whole_shared_pool`, `pool_logical_bytes` and `pool_allocated_bytes`
fields. Paths, raw Incus/API responses, arbitrary guest content, config and
subprocess output are excluded from these records. The existing private fixture
recovery catalog remains separate; these receipts neither grant cleanup
authority nor prove native acceptance without the exact test result.

Retained-archive receipts project only numeric logical/referenced allocation,
filesystem type, hashed filesystem/file identity, the whole-file SHA-256, verified
component role/bytes/digest, component total and envelope overhead. The manifest's
source name, repository names, routing and arbitrary metadata are not serialized.
`payload_role=delta` relationship records allow only
`separately_materialized_from_source`, `inconclusive_source_shared` and
`inconclusive_baseline_shared`. These are bounded observations, not pairwise
sharing or transient-peak claims. See the
[archive measurement contract](../design/btrfs-storage-layout.md#retained-native-archive-and-import-materialization-measurement).

## Adding or changing logs

Before adding a log event, check:

- Is this event operationally useful?
- Is its level consistent with this document?
- Can the same information be a structured field instead of message text?
- Does it duplicate an ERROR already owned by another layer?
- Could any value contain a credential, request body, private key, token, header, or arbitrary subprocess output?
- Will the field name remain stable enough for CI/debugging tools to consume?

Logging changes should include focused tests when they introduce a new redaction rule, field contract, format behavior, or failure boundary.

The capability audit field `environment_instance` identifies one canonical Environment creation independently of its reusable display name. It is a random public identifier, not a credential or provider ownership token. Audit records retain it for policy and execution correlation.

The `policy-saved` Capability audit event includes `saved_scope`, separate from
current exact attributes. It contains only validated Policy-visible authority and
explicit provider-declared wildcards, never credentials, packs or opaque parameters.

Configuration changes audit `configuration-change-requested` before mutation and
`configuration-changed` after durable replacement. Only the operation ID and
`previous_revision` / `revision` hashes are recorded under
`policy.configuration`; complete rules, resource values and editor contents are
never logged by this path. A failed completion audit yields no successful receipt.

Project setup failures expose only allowlisted `stage` and `error_code` plus the
numeric `exit_code`. Stages distinguish lookup/recipe/start/execute/script;
unknown response values become `unknown`/`internal`. Raw backend errors, recipe
contents and process output are not copied into diagnostic fields.

## Proxy upstream diagnostics

The HTTP/CONNECT boundary owns the single `component=proxy`,
`operation=egress_connect` ERROR for upstream failure. Fields are `environment_id`,
`target_host` (authorized canonical hostname), `target_port`, `protocol` and
`reason`. Fixed reasons are `dns_lookup_failed`, `dns_empty_result`,
`address_loopback`, `address_disallowed`, `dial_failed`, `upstream_request_failed`,
`canceled` and `timeout`. Context cancellation/deadline takes precedence over
wrapped failure reasons. An intermediate failed address followed by a successful
pinned dial is not logged as a failed operation. Raw resolver/dialer errors,
resolved IPs, full URLs, headers and bodies are excluded at every log level.

## Daily operation diagnostics

Host setup uses fixed `stage`, `state` and `reason` fields, plus `request_id` and
`duration_ms`. Its controller owns the single ERROR; individual stages are INFO
observations. Progress uses stderr and rejects arbitrary peer fields. Journal
retention belongs to systemd-journald. Helper exit 42 is the fixed native WSL
binfmt incompatibility code, not parsed stderr. See
[setup diagnostics](../design/trusted-host.md#setup-progress-and-failure-diagnostics).

Host customization keeps bounded stdout/stderr in a private result, displayed only
by explicit `haco setup --script-result`. Raw output and the result object never
enter structured logs, progress-stage fields or audit data.

The Windows review executable owns the single `notification_review` ERROR for
unavailable native review. `stage` is limited to registration, session_plan,
ownership, activation, clear, peer_start, review, events or unknown; `reason` is
unavailable, timeout or canceled. A validated native display result can additionally
report `native_stage` (runtime/xml/create/identity/show/history) and numeric
`native_error` (HRESULT). Raw errors, controller replies, XML, page tokens, paths
and subprocess output are excluded. The installed probe reports only these fixed
classifications and exit/expected-text booleans when an assertion fails.

Native notification renderer failures also record numeric `exit_code` and
`duration_ms`. Exit -1 means that no portable exit code is available, including
failure before child startup. Context cancellation/deadline classification takes
precedence over child output. The same review boundary owns the single ERROR;
raw process errors, stdout and stderr are not logged.

Renderer failures also include `native_progress`, the last complete fixed stage
observed from at most 512 bytes: runtime, input, decode, winrt, xml, create,
identity, show, history or complete. Missing, partial, oversized or unrelated
diagnostics become unobserved. This observation cannot confirm rendering,
execution or approval, and never overrides a timeout or cancellation.


COM activation failures include `activation_stage` (initialize/register/create/dispatch) and numeric `activation_error` (signed HRESULT). Read-only activation deadlines/cancellation retain their context classification across COM and private peer shutdown. No raw native error or private request is logged.

Notification refresh failures now preserve fixed service-operation reasons (`notification_enable_state_failed`, `notification_activity_failed`, `notification_disable_failed`, `notification_reload_failed`, `notification_failure_state_failed`, `notification_reset_failed`, `notification_enable_failed`, `notification_restart_failed`) at the existing setup boundary. Private helper exits 50–57 are recognized only for refresh. Raw output is not forwarded and cancellation retains precedence.

Git reconciliation reuses the synchronized capability audit: fixed git-push-started/confirmed/observed records carry request and Environment creation identities, source ownership, registered remote, ref and old/new OIDs. Observation records retain a separate read-request identity. These are audit facts, not operational log dumps; credentials, raw subprocess output and complete Git configuration are excluded.

Cache management returns named area results separately from diagnostics. Its failure boundary logs only the fixed operation name and classified failure code with component `cache`; settings documents, paths, native responses and raw errors are not logged.

Cache maintenance uses the same `component=cache` boundary with fixed operations `cache.history` and `cache.clear`, and a fixed `failure_code`. Review revisions, native resource locations and raw provider errors are not logged.

Named collection recovery uses the existing cache failure boundary and fixed `operation=cache.recover`. Exact ownership records and raw provider errors remain excluded from logs.

Windows reclamation preparation/launch errors use the existing helper error boundary
with fixed `phase`, `stage` and numeric `native_error` diagnostics. The failed-command
stdout receipt contains only the allowlisted stage and code, never raw error text.

Installed Windows reclamation CI records bounded `origins` for live WSL launchers
and `host_origins` for WSL host processes, even when their launcher has exited.
Both use the same fixed parent categories and reject missing/reused parent
identities. Raw names, paths, PIDs and command lines remain excluded. These
Windows-wide observations diagnose timing; they never authorize a stop or compaction.

A separate bounded Windows process-start subscription records short-lived launchers
that can disappear between snapshots. `reclamation_windows_start` emits only
fixed `state`, `kind`, parent `chain` and elapsed `duration_ms`; parent PID reuse
is rejected against the event's UTC creation time. At most 128 events are retained
for 700 seconds, with explicit unavailable/truncated results. Raw WMI fields and
errors are discarded. This observer never enters WSL, changes a worker result or
kills the worker; teardown stops only its own observer process.

The observer reader owns its buffered pipe and closes it after reading ends.
Teardown reports unavailable when its bounded join leaves that reader alive;
it never closes the reader's buffer concurrently or replaces the primary failure.
Fixed, flushed `reclamation_user_path` phase receipts distinguish registration,
history, terminal entry/dispatch, worker observation, return/status, observer stop
and retained-data verification. Workflow receipts separately identify both
regression scripts before the journey driver. These labels do not establish a
worker result or diagnose a historical run whose logs are unavailable.
Receipt output failure never skips observer cleanup or changes product acceptance.

The fixed reclamation status/process queries and their native projection fixtures
capture stdout in a private temporary file, discard stderr and wait for their
exact child for 25 seconds. Timeout cleanup stops only that child and waits at
most five more seconds; timeout or unconfirmed termination remains a failure,
regardless of captured output. No worker tree is stopped or operation retried.
Successful observations require zero child exit and the existing complete
expected-document validation within 16 KiB. These commands are verified single
emitters that finish their response before exiting; this helper is not for
commands with concurrent or later output writers and does not establish pipe EOF.
Windows delete-on-close storage can remain until an inherited handle closes;
closing the parent's capture does not prove immediate file removal or descendant
exit. This correction does not introduce a global journey deadline or change the
retention-operation budgets, and does not attribute earlier timeouts to this path.

The disposable VS Code acceptance observer records only fixed progress phases in
exclusive local markers bound to the fixture authority and nonce. After failure,
the wrapper reads at most 18 regular marker files, up to 512 bytes each, and emits
only allowlisted phase names and an invalid-input boolean. It excludes raw editor
logs, paths, command lines, errors and fixture identities. Missing progress does
not prove nonactivation; the observer or its local writes may be unavailable.
The reader checks single-link regular, non-reparse file type and path/descriptor
identity before and after reading, discarding observed changes. It is limited to
the trusted disposable local fixture directory and its trusted parent path.
Portable Python open does not provide atomic Windows no-follow or nonblocking
protection; these snapshots do not defend against hostile concurrent replacement
of a marker or its parent path.
Signals are observations, not an event timeline or acceptance receipts. Neither
the cold reconnect route nor the 360-second observer and 600-second wrapper
deadlines change; the exact final receipt remains mandatory.

Caught remote-filesystem failures additionally retain a fixed suboperation
(marker read/validation, editor write/open/text validation/show), an allowlisted
error category, and monotonic milliseconds from observer activation to the caught
failure. The wrapper projects these fields and existing completed check names;
unknown values are unobserved and an unavailable clock is null. Error messages,
stacks, paths, fixture identities and arbitrary error codes are never emitted.
Classification or diagnostic output failure cannot replace acceptance or interrupt
owned-probe cleanup. These fields neither establish remote readiness nor alter
operation ordering, retries, deadlines or the mandatory final receipt.

Windows SSH acceptance diagnostics emit only fixed `windows_ssh_acceptance`
phases/states, monotonic elapsed milliseconds and completed-capture metadata:
stdout/stderr UTF-16 code-unit counts, child exit code and capture duration.
Progress categories distinguish ProxyCommand invocation, local/remote version
exchange, banner timeout/invalid/closed, controller readiness and the existing
SSH/WSL observations. They neither establish identity nor turn a transport
failure into a successful changed-key refusal. Missing categories do not mean
empty output. Raw output, command arguments, paths, peers and keys are excluded.

A finally-emitted summary preserves the primary failure and reports all fixed
Desktop probe names plus Policy removal, disconnect, Environment deletion,
post-deletion refusal, Workspace, Base and local-file cleanup outcomes. Completed
means the existing cleanup operation succeeded, including a Policy-removal no-op;
it does not add an independent revocation or absence probe. The Environment
receipt distinguishes no creation attempted, successful ordinary deletion and
unconfirmed deletion. Blocked or unconfirmed cleanup does not prove absence;
disposable runner cleanup does not supply that proof. Receipt serialization/write/flush failure never changes
acceptance or interrupts cleanup. Existing commands, deadlines, exact ownership
checks and host-key refusal criteria remain unchanged.

The preview browser fixture emits one fixed `windows_preview_browser` record at
the start of its existing finally cleanup. It records the executable file's four
numeric version components at observation, process start/timeout/exit status,
exit code and monotonic milliseconds. Each stream distinguishes missing,
faulted (including canceled), partial, completed or unavailable capture. Only a
completed decoded string supplies its UTF-8 encoded byte count; this is not a
measurement of raw pipe bytes. The stdout marker observation is null until the
capture completes. Missing or partial capture never means empty output or an
absent marker. Observation does not wait for a stream task.
Raw streams, version strings, URLs, paths, arguments and environments remain
private. Metadata, serialization and sink failures cannot replace acceptance or
interrupt owned cleanup. The 30-second browser deadline, zero-exit/marker
requirements and exact process/profile cleanup remain unchanged. The receipt
does not prove the cause of a timeout, graceful exit after a kill, or later
cleanup completion; it adds no retry or browser capture flag.

The Windows tunnel fixture adds fixed phases on its existing monotonic clock for
Ctrl+C, the complete command-exit receipt, the existing failed-connect check, shell return, terminal
return and finally cleanup. Terminal observations report the existing exit-status
read as known or unknown, fixed reader/run-stop categories, reader liveness and
the existing force-termination attempt/boolean return. Unknown is not successful
termination. Application-observer liveness is sampled only after its existing
bounded join. No extra process, WSL readiness, version or init-crash probe runs.
`listener_connect_failed` means the existing connection attempt raised an
`OSError`, including timeout or permission failure; it does not prove absence.
These receipts exclude raw exceptions, output, paths, arguments and identities;
accessor, serialization, write and flush failures cannot affect acceptance or
cleanup. These synchronous observations do not add a diagnostic I/O deadline.
Existing actual cleanup-operation exceptions still propagate and can
replace a primary exception or skip later cleanup; this diagnostic change does
not alter that control flow. A tunnel PASS precedes finally and does not establish
graceful terminal exit or subsequent WSL health. Native completion-transport
start/cancellation and WSL init state remain unobserved: the native companion does
not initialize a shared logger, and this fixture does not add one or change levels.
