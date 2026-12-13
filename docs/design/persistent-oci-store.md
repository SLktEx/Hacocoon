# Persistent OCI Store

The Standard [Workspace workflow](workspace-workflow.md) retains auto/none/explicit
Store selection in the local work reference. Automatic selection reuses one
retained Workspace-bound Store when no automatic ID exists, including forked
Stores; ambiguous or incomplete associations require explicit resolution.
Stopped data forks copy guest-modified OCI into a fresh owner before publishing
the destination work, and never publish guest data back into trusted Host.

Status: implemented for containerd/nerdctl; packaged acceptance is recorded in
[implementation status](../IMPLEMENTATION_STATUS.md). Docker data-root configuration is implemented; full Docker Store compatibility
acceptance remains partial. Container tooling remains optional and is not installed by Core.

An Environment has a disposable root filesystem, a persistent Workspace and an
optional persistent OCI Store. The controller owns the Store catalog and its
exclusive attachment reservation. Incus owns its Btrfs custom volume. See
[ADR 0014](../adr/0014-persistent-managed-resources.md) and the
[Workspace lifecycle](workspace-abstraction-and-lease.md).

```bash
haco plugin oci store create dev
haco plugin oci store list
haco plugin oci store inspect dev
haco env create --workspace managed:work --resource oci:dev first
# Install the optional runtime, then pull/build inside first.
haco env delete first
haco plugin oci store inspect dev
haco env create --workspace managed:work --resource oci:dev second
# Install the same runtime version; previously stored images/cache are available.
haco env delete second
haco plugin oci store delete dev
```

Create records an exact provider identity and random ownership token before any
provider mutation. Only a verified volume becomes ready. Environment creation
reserves the Workspace and Store atomically; concurrent RW attachment and Store
deletion while reserved fail closed. Stop retains the reservation. Environment
delete removes only the runtime and releases its reservations after confirmed
absence. Explicit Store delete excludes new attachment, verifies ownership,
deletes the volume, confirms absence and then removes its catalog entry.
Uncertain create/delete results retain ownership for inspection and explicit
retry. No background collection deletes unused Stores.

The instance receives only this volume at `/var/lib/hacocoon-oci`. The optional
Incus attachment enables unprivileged nesting without changing its network or
anti-spoofing rules. Its containerd configuration uses:

| Data | Location | Lifetime |
|---|---|---|
| Images, content/layers, snapshots and metadata | `/var/lib/hacocoon-oci/containerd` | Store |
| Docker images and persistent daemon metadata | `/var/lib/hacocoon-oci/docker` | Store |
| Docker process state and socket | `/run/docker`, `/run/docker.sock` | Environment |
| Local BuildKit build cache | `/var/lib/hacocoon-oci/buildkit` | Store |
| containerd process state and socket | `/run/containerd` | Environment |
| BuildKit process/socket | `/run/buildkit` | Environment |
| Runtime binaries, service process and rootfs | Environment rootfs | Environment |

This follows [containerd's root/state separation](https://github.com/containerd/containerd/blob/main/docs/ops.md).
Stored container metadata may remain, but tasks and running containers are not
migrated or automatically resumed. Select compatible runtime versions when
reattaching. Runtime version upgrades, broad image compatibility and cache
compaction are outside this PoC.

Install containerd, runc, nerdctl and (for builds) BuildKit in the Environment
using its permitted package/download proxy or a prepared Base. No custom Base
builder is required. The attachment writes `/etc/containerd/config.toml` and an
Environment-local `buildkit.service` using the native snapshotter. It waits a bounded
period for the guest systemd manager before configuring services; a readiness
failure fails creation through the normal ownership-preserving cleanup. Start the
optional services when installed. Daemon-side registry operations also need the
Environment's existing credential-free Standard proxy. Configure this inside the
Environment (and retain exact registry/download Policy on the Physical Host):

```bash
for service in containerd buildkit; do
  mkdir -p /etc/systemd/system/$service.service.d
  printf '[Service]\nEnvironment="HTTP_PROXY=%s" "HTTPS_PROXY=%s" "NO_PROXY=%s"\n' \
    "$HTTP_PROXY" "$HTTPS_PROXY" "$NO_PROXY" \
    > /etc/systemd/system/$service.service.d/proxy.conf
done
systemctl daemon-reload
systemctl restart containerd buildkit
nerdctl --snapshotter native pull --unpack=false docker.io/library/busybox:latest
nerdctl --snapshotter native build --network none -t example:local .
nerdctl --snapshotter native run --rm --network none example:local
```

The validated containerd 2.2 / nerdctl 2.3 combination uses `pull --unpack=false`:
content is stored first and native snapshots are prepared by `run`. Its transfer
service default unpack configuration does not select the native snapshotter.
Use `--snapshotter native` consistently for run, build and image inspection.

Pulled and built images in the same containerd namespace remain after a later
reattachment. A different Store starts with separate image/cache data. No Host
runtime process, credential, Docker/containerd management socket, writable Host
runtime directory, `/run`, or Windows authority is shared. Registry credentials
are not provisioned into a Store by Hacocoon. Treat Store contents as untrusted
Environment data and do not attach them to the trusted Host.

## Docker in the managed Base

The managed `ubuntu-26.04-openssh` Base recipe installs pinned Docker static
binaries alongside nerdctl. Docker's engine-side binaries and private containerd
service belong to that Base. The containerd service stores data below
`/var/lib/hacocoon-oci/docker/containerd/daemon` and uses
`/run/docker/containerd/containerd.sock`; it does not replace nerdctl's service or
socket. The Base writes the existing managed Docker data/transient roots before
the first boot, so normal Environment initialization can validate the same layout
without changing active daemon storage. Docker retains its upstream storage-driver
selection; the recipe does not enable experimental image-store migration.

Both Docker services require `/var/lib/hacocoon-oci` to be a mount point. They are
installed without being enabled or started. This avoids both first-boot writes to
an unconfigured root and automatic restart-policy execution from copied Store
metadata. After ordinary Environment creation and initialization, a guest
administrator can explicitly start Docker:

```bash
# Inside the prepared Environment with an attached OCI Store, as guest root.
systemctl start docker.service
docker info
```

This starts the private containerd dependency as well; stopping or restarting
Docker propagates to that dependency. Explicit start may resume containers whose
stored restart policy requests it. Environment stop preserves the Store, and
Docker requires another explicit start after resuming the Environment unless the
user has deliberately enabled the service. An Environment without an OCI Store
can use the CLI but these services do not start. The Base grants no additional
nesting authority, Docker group membership or registry credentials. Workloads can
run as non-root users; daemon administration remains a separate guest privilege.
Registry operations still require the existing credential-free daemon proxy and
exact Policy permissions.

The recipe and configuration are repository-tested. The existing required
`TestRealIncusPackerBaseBuildE2E` also builds the shipped recipe and exercises an
ordinary Workspace with an owned OCI Store: explicit Docker startup, an offline
UID 1000 workload, stop/resume without automatic Docker startup, and continued
use of the same image and Workspace. These checks require actual Incus execution;
their test definitions alone do not establish acceptance. Copied Host image reuse
and Snapshot compatibility still need separate acceptance for this Docker version
and layout. See the
[Base recipe](../../internal/adapters/incus/defaults/ubuntu-26.04-openssh/README.md)
for its build entry and pinned versions.

The same owned Environment also runs the bounded
[Hacocoon project self-build acceptance](packer-base-builds.md#offline-project-self-build-acceptance).
This supplies project source and tooling explicitly; it does not add Go to the
Base or establish human/AI handover or AI inference.

### Detached workload caller lifetime

After explicit Docker startup, an Environment administrator can use Docker's
existing [`run --detach`](https://docs.docker.com/reference/cli/docker/container/run/#detach)
to return a container ID immediately. The Docker daemon owns that container's
lifetime after the launching `haco exec` finishes. This does not change ordinary
[`haco exec` cancellation](controller-client-transport.md#environment-execution-and-cancellation)
or add a Hacocoon job API. The administrator retains the full container ID,
an operation-specific name and ownership labels, and checks them with the pinned
image and current state before later actions. An uncertain creation remains
owned; do not retry by name or substitute a similarly named container.

Separate `haco exec ENV -- docker --host unix:///run/docker.sock ...` calls can
inspect the retained container, retrieve its logs, wait for completion and read
Workspace artifacts. Docker [`wait`](https://docs.docker.com/reference/cli/docker/container/wait/)
prints the container's exit code; this is distinct from the wait client's exit
status. Canceling that caller cancels waiting. Deliberately stopping the workload
is a separate [`stop`](https://docs.docker.com/reference/cli/docker/container/stop/)
operation against the verified full ID. While one `haco exec` holds the same
Environment's lifecycle lock, another execution cannot supply a completion signal;
cancel the waiting caller before the next command if the workload needs that input.

The existing Packer native fixture defines an offline acceptance using its
prepared shell image, ordinary Workspace and managed Docker daemon. All three
containers run as UID/GID 1000 with `--network none`, a read-only rootfs, dropped
capabilities, no-new-privileges, no restart policy and only their own Workspace
area mounted. Root Docker/control sockets and credentials are not mounted into
the workloads. Administration remains guest-root work, not authority delegated
to the non-root workload.

A ready/release FIFO makes completion independent of the original caller. Separate
ordinary CLI calls verify inspect state, distinct stdout/stderr, exit 17 and the
recovered artifact bytes and UID/GID. The fixture also cancels an exact `docker
wait` caller, requires CLI exit 130 and waiter PID/starttime absence without an
Environment restart, and verifies the container remains running. A bounded,
read-only provider observation checks that the same PID has become the intended
Docker wait process while the lifecycle lock is held. It cannot signal, repair or
release anything. Explicit stop targets only the full owned container ID; a
second live container must remain unchanged. Successful cleanup removes only the
three verified, exited IDs and confirms their absence. Unknown ownership or
failure retains the parent's Environment for diagnosis.

[Exact-source native execution](../status/acceptance-evidence.md#pinned-plugin-detached-native)
passed this handshake on `4c590e0f`; that candidate still failed its separate
10 GiB snapshot lane. The handshake adds no mandatory three-minute sleep and does not prove a detached
workload ran longer than 150 seconds, resolve a particular caller's 150-second
limit, or establish Codex inference. Longer attached CLI measurements are separate
evidence. Environment stop/restart does not automatically start Docker or resume
these containers; the existing explicit-start contract is unchanged.

## Default Environment creation flow

Status: **partial**. Default copy/reuse and opt-out are implemented. The bounded
installed Ubuntu CLI gate passed automatic Host image copy, detached deletion,
same-Workspace retained Store recreation and populated-Host opt-out; see
[the exact evidence](../status/acceptance-evidence.md#installed-oci-cli).
[Offline UID 1000 Docker execution and explicit restart](../status/acceptance-evidence.md#current-practical-acceptance)
passed on the identified accepted source. Broader Docker/runtime acceptance remains incomplete.
Old-version and custom OCI layout migration are outside the current [#275](https://github.com/SLktEx/Hacocoon/issues/275)
scope; current-version Workspace/OCI data retention and ownership checks remain
required. The explicit Store
commands above are implemented advanced/recovery operations, not the intended
ordinary create sequence. Environment creation must automatically make an independent
Btrfs COW copy of the actual image storage area used by Docker/nerdctl in
`haco-host`. It must not enumerate/select images and export/import them into a
reconstructed publication. Tags, local images, layers and runtime metadata travel
as part of the storage area. The goal is a fast area-level copy that makes the
same local images available immediately with a compatible runtime.

A single optional `--no-oci` opt-out is implemented. Existing wiring consumes a
ready source-only `oci-source:host`. Ordinary `haco setup` now connects the
managed area for a fresh Host and configures its rootful containerd/Docker data
roots. No extra daily command is required. Unsupported existing data or custom
configuration is refused; do not remove existing data to bypass the
check. Repeat setup verifies the binding without rewriting the source. The copy
provider repeats readiness/configuration validation immediately before its journal
and pause, so a changed Host layout is not silently treated as the managed source. The proposed image-inventory producer was withdrawn because it did not
satisfy this requirement. A prepared empty/synthetic source is not acceptance of
Host image delivery. See [ADR 0031](../adr/0031-host-oci-area-copy.md).

Core keeps a provider-neutral initialization contract and neither runtime is a
mandatory Core dependency. The maintained local setup supplies
[standard Host tools](trusted-host.md#standard-host-tools); Environment/Base
runtime selection remains independent. Missing optional Environment tooling leaves non-OCI creation usable;
a configured copy failure must be reported with retained exact ownership rather
than silently producing empty content. No registry pull occurs during copying.

Before copying, stop all writers and prevent their restart. Copying a live daemon
root is not accepted. The area includes image data and required runtime metadata,
but excludes `/run`, management sockets, Host credentials and unrelated Host
volumes. Docker and containerd formats remain distinct and require independent
acceptance. Do not replace this operation with save/load, Seed construction or
per-image filtering. Runtime binaries belong to the Environment/Base integration;
data reuse is not proof that a compatible runtime is installed.

The source remains Host-owned; a copy receives fresh ownership and is never
reattached to Host. Reusing a Workspace's retained Store preserves guest changes.
Copy failure must retain source/target identities and the writer-stopped state
until completion or absence is proven. The backend now permits the exact owned Host area only through the pause/copy/resume
protocol in ADR 0031; other attached sources remain refused. This is a provider
slice with fresh Host binding, not existing-data migration or application recovery acceptance. Dedicated Host-area copy and independent image-use/mutation/deletion fixtures passed. The installed Ubuntu CLI also passed exact image/Store identity retention through deletion and same-Workspace recreation. [Offline Docker workloads passed](../status/acceptance-evidence.md#current-practical-acceptance); broader installed/runtime configurations and interrupted-operation combinations remain incomplete. This is separate from the [installed OCI CLI evidence](../status/acceptance-evidence.md#installed-oci-cli).

## Independent offline copies

Status: implemented at the repository and real-Incus storage boundary. End-to-end
OCI image distribution from trusted Host remains **partial**. See
[ADR 0015](../adr/0015-offline-persistent-resource-copy.md).

Reuse the existing create operation when a new Environment needs an independent
copy of a prepared Store:

```bash
# Gracefully stop workloads and delete the old Environment to release its Store.
# Environment deletion retains its Workspace and Store.
haco env delete first
haco plugin oci store create dev --from shared
haco env create --workspace managed:work --resource oci:dev second
```

Here `shared` is an existing Store previously prepared in an Environment, not a
Host daemon directory. `--from shared` may precede or follow `dev`. Omitting it
still creates an empty Store. Copying requires an unleased source: stopping an
Environment alone retains its reservation. Runtime/tool installation is still
required in the new Environment. Copies preserve Store data; they do not start
containers or copy the old Environment rootfs, `/run`, sockets or credentials
from trusted Host. Hacocoon does not provision registry credentials into Stores;
any credentials a user manually placed in source data would also be copied.

The Incus adapter requires the same Btrfs pool, independently validates ownership
and `used_by`, supplies new ownership markers and preserves idmap metadata. Incus
performs the volume-only COW copy. Source and copy can later be used by separate
Environments, changed or deleted independently. Core never parses image contents
or accesses the Btrfs mount directly.

During copying, source attachment/deletion and target attachment/deletion are
blocked by the durable catalog reservation. On success the target is `ready` and
the source is released. A failed/timed-out copy stays `creating` with an exact
`copy_source`; `inspect`/`list` show these recovery details. Recovery for a durable positively completed copy is described below. Unknown
completion is not recovered automatically. Do not retry by editing state or deleting provider objects:
an asynchronous Incus operation may still be running even if its destination is
not yet visible. An explicit future recovery path must prove operation quiescence.

Repository regressions cover malformed/foreign/busy source observations, idmap
preservation, CLI/RPC validation, reservations, restart, duplicate operations and
failure retention. `TestRealIncusPersistentCopyE2E` uses a dedicated test-owned
pool/project and synthetic data to verify Btrfs parent UUID, independent writes,
source deletion and exact cleanup. It is included in the existing real-Incus GHA
workflow. This is storage acceptance, **not** image/runtime or installed CLI
acceptance. Reproduce on a root Linux/WSL host with Incus and Btrfs:

```bash
HACO_E2E_INCUS_PERSISTENT_COPY=1 go test -count=1 \
  -run '^TestRealIncusPersistentCopyE2E$' -v ./internal/adapters/incus
```

The former `hacoq plugin oci distribute` CLI, RPC, archive service and save/load
adapter remain removed. [ADR 0012](../adr/0012-one-way-oci-distribution.md) is
historical. Revised B4 requires both persistent Stores and independent COW image
delivery; Store reattachment alone does not complete that request. Actual Host-area copying has scoped Docker/nerdctl fixture acceptance below. Complete installed runtime compatibility and recovery from unknown copy completion remain follow-up work. Never attach guest-populated Stores to trusted Host.

## Docker root configuration and actual Host-area acceptance

Normal Store attachment also configures `/etc/docker/daemon.json`. It preserves
unrelated options and writes the managed `data-root` and `exec-root` atomically.
Conflicting roots, existing default-root data, active Docker units, symlinks,
hardlinks, writable or malformed configuration are refused before replacement.
An already matching configuration is reused. Existing-data migration remains
unimplemented. No additional daily command or mandatory runtime installation is
introduced.

The owned Host-area E2E can build and run actual Docker/nerdctl images in the Host,
copy its area through the canonical resource service, and run the same identities
in a separate networkless instance with `--pull never`. The copy path does not
export/import images. Docker 28.5.2 uses vfs and nerdctl 2.3.5/containerd 2.3.3 uses
the native snapshotter in this fixture. It verifies independent image deletion and
exact owned cleanup. Runtime binaries and build context are fixture inputs, not
shared Host management sockets or credentials.

The separate [installed Ubuntu CLI gate](../status/acceptance-evidence.md#installed-oci-cli)
passed image identity and retained-Store recreation without guest runtime execution.
Other drivers/versions and full installed runtime use remain separate scopes.

The maintained Btrfs GHA job enables this extension. On a dedicated root
Linux/WSL Incus host, prepare a new fixture directory and run:

```bash
python3 tools/prepare-oci-runtime-fixture.py /tmp/haco-oci-runtime-assets
CGO_ENABLED=0 go build -o /tmp/haco-oci-runtime-assets/oci-probe ./internal/adapters/incus/testdata/oci-probe
go test -c -o /tmp/haco-area.test ./internal/adapters/incus
HACO_E2E_INCUS_HOST_AREA_COPY=1 HACO_E2E_OCI_RUNTIME_ASSETS=/tmp/haco-oci-runtime-assets \
  /tmp/haco-area.test -test.run='^TestRealIncusHostAreaCopyE2E$' -test.v -test.timeout=14m
```

A failure retains the printed project and catalog for inspection. The explicit
`TestCleanupRealIncusHostAreaFixture` helper accepts only the exact printed
`HACO_E2E_CLEANUP_AREA_PROJECT` and `HACO_E2E_CLEANUP_AREA_STATE`; it revalidates
ownership, both consumers and absent pending-copy state, then uses canonical
resource deletion. It is fixture teardown, not an operator recovery API.

## Retrying a positively completed copy

A `creating` copy can retain `copy_completed: true` after the provider finished
but Host restoration or publication failed. The controller verifies the exact
source/destination and finishes that copy on ordinary Host setup/entry or a retry
of Environment creation. It reuses the same volume and ownership. While a copy
is pending, source/target attachment and deletion remain blocked.

If the Host is paused and cannot run a command itself, invoke ordinary
`haco setup` from the Physical Host. On WSL this can be invoked as:

```bash
wsl.exe -d <distribution> -u root -- /usr/local/bin/haco setup
```

This does not turn unknown copy completion into success. A missing completion
receipt or incompatible journal remains recovery-required. Do not edit the state,
remove the provider marker or force a restart. See
[ADR 0033](../adr/0033-completed-copy-recovery.md) for the exact proof and remaining
unconfirmed-operation gap.

## Store registration from a snapshot

Implemented internally: `RestoreSnapshot` copies the saved OCI volume into a
new ordinary Store with a fresh owner, optionally associated with the newly
restored Workspace. Incus performs an independent same-pool Btrfs copy. No old
Store, Base, image cache, default profile or Host source area is required. Saved
config/ownership is cleared except necessary Incus idmap bookkeeping.

The catalog atomically reserves the ready snapshot and new Store identity before
copy. It records `created` immediately after provider completion, verifies the
volume, then publishes `ready` and releases the snapshot reservation. These are
storage ownership receipts, not runtime resume/rollback states. Failure attempts
bounded cleanup with an exact owner comparison; uncertain deletion keeps both
residue identity and snapshot reservation for explicit Store cleanup. Normal
Store deletion refuses an active creating/created restore; it can retry a failed
cleanup already marked deleting. A process crash before failure handling retains
the exact record for owned cleanup after stopping the controller, rather than
allowing a delete to race a possibly live copy. Automatic crash recovery is not
implemented. Ordinary
Env deletion still preserves the Store. No pre-restore backup is created.

Schema 11 adds the temporary saved-source reference and `created` receipt. Schema
10 and earlier supported catalogs migrate on write without removing existing
snapshots, legacy Base components, backup manifests or Store data. Old controllers
reject schema 11; stop the controller before changing binaries and never relabel
the schema manually. Runnable Env activation and public snapshot/restore are implemented through
the current canonical lifecycle; see [snapshot design](environment-snapshots.md). File-copy acceptance does not establish live OCI database consistency.

## Explicit retained Store deletion

Implemented: `haco plugin oci store list [--json]` reports each Store's exact owner,
role (Host source or independent copy), Workspace, Environment/lease users,
pending copies and independent saved snapshots. `delete [--yes] <store>` previews
that identity and asks for confirmation; use `--yes` for deliberate automation.
The JSON list now includes a `uses` projection alongside existing `resources`.

The reviewed owner is required by the controller, so replacing a same-name Store
cannot redirect the deletion. Host sources, incomplete creation, active users and
pending copies are refused. Incus child snapshots, backups or snapshot schedules
also block deletion; those children would otherwise disappear with their parent.
The preflight runs before the catalog enters its existing `deleting` state, and
native checks repeat at deletion. Ambiguous cleanup retains the exact owned record
for an explicit retry. Independent Hacocoon snapshots remain readable without the
original Store. No automatic backup, GC or additional cleanup catalog is added.

This removes the selected entire Store, including images, runtime metadata, build
cache and persistent container data. Individual image/layer cleanup belongs to the
OCI runtime and is not implemented by this operation. Normal Env deletion still
retains the Store and Workspace. Existing catalog schema 13 and saved data are
unchanged; no data migration is required. Old direct delete RPC callers must send
the reviewed owner, and scripts consuming list JSON must use `--json`.
See [ADR 0044](../adr/0044-explicit-oci-store-deletion.md).


## Individual images in an attached Store

The OCI plugin delegates individual image inventory and deletion to the selected
runtime. See [image deletion](oci-image-deletion.md) for commands, native ID
semantics, review guards and the remaining Host-source/detached-Store scope.
