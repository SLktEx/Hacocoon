# Environment creation and immutable configuration

[日本語](environment-creation.ja.md) | English

`haco open` continues the last opened Environment, starting it if stopped. With
no Environments, it creates one from the configured default Image. An empty
Repository registry produces an empty Workspace. `haco open --new [IMAGE]`
always creates a new Environment; `haco create IMAGE` creates it stopped and
never launches a desktop client. Names are generated unless `--name` is supplied.

## Source selection

The creation service selects exactly one source:

1. `--snapshot SNAPSHOT`: use the saved Image, independent Workspace copies,
   OCI data and saved configuration. Current repositories/default Image are ignored.
2. Positional `IMAGE`: use that Image without changing the default setting.
3. Neither: use the configured default Image.

A Snapshot cannot be combined with an explicit Image or Volume. `create` requires
an explicit Image. Both commands use the canonical Environment lifecycle. Only
`open` follows creation with start and client launch. `--client none` supports
headless use; with it, `--json` returns Environment metadata.

`haco image default` displays the reference; `haco image default IMAGE` validates
and saves an existing Image. Initial Host setup prepares the managed OpenSSH Base
and selects it only when no preference exists. The protected Environment JSON catalog
stores `default_image` and `last_opened`. These are references, not new resource
types. Existing Environment revisions never change when the preference changes.


For `haco env create --workspace PATH NAME`, an explicit `--base IMAGE`
wins without reading the preference. Otherwise the CLI inspects the configured
Image before requesting creation. An unreadable preference or a missing or
invalid configured Image stops creation. Only an empty preference leaves
selection to the provider (Incus uses `haco/ubuntu-26.04`).

For example, with an existing `my-tools` Image and a Host Workspace at `/work`:

```bash
haco image default
haco image default my-tools
haco env create --workspace /work dev
haco image default haco/ubuntu-26.04
```

The last command explicitly selects the raw built-in Image. To restore the
setup-selected SSH-ready Image instead, use the name printed by the first
command. The preference is shared with `haco open --new`.

Catalog version 17 adds these references and ownership fields. Version 16 upgrades
without changing existing Environment lifetimes. Existing installations with no
default can run setup or `haco image default IMAGE`; old binaries reject the new
catalog rather than discarding its fields.

## Initial Image preparation

After the normal trusted Host and tooling are ready, setup builds the shipped
`ubuntu-26.04-openssh` recipe through the ordinary `haco base build` CLI inside
that Host. The existing nested Packer worker exports an image and uses canonical
controller archive import, publication and cleanup. Physical Host code never
evaluates HCL. Build-time downloads use the trusted Host's normal network; setup
does not add Environment Policy rules or change default deny. This first build
requires network access, storage and time within the existing 15-minute setup
budget. Explicit Packer builds retain their separate, uncapped default duration.

The resulting Image includes `sshd` before an ordinary Environment starts, so its
first SSH setup needs no package download. The recipe's other tools retain their
existing [managed OCI requirements](persistent-oci-store.md). Raw `haco/ubuntu-*`
sources and explicitly selected custom Images keep their existing behavior.
Existing defaults, including old raw-image defaults, are preserved. Changing a
default never upgrades an existing Environment's pinned revision.

One private receipt under the controller root's `initial-image/` directory records
the Host incarnation, shipped recipe digest, random operation, Image name and
result. The name is `ubuntu-26.04-ssh-<operation>` and retains the full 32-digit
hexadecimal operation ID. With the adapter's `hacocoon-base-` prefix, the native
alias is 63 bytes, within [Incus's 64-byte limit](https://github.com/lxc/incus/blob/v7.0.2/shared/validate/validate.go).
The shared recipe name is not overwritten. Setup accepts only a ready result with an immutable revision,
confirmed canonical cleanup and matching native Image inspection. The preference
write is atomic and preserves an operator choice made while the build ran.
A confirmed receipt can be reused after preference persistence fails or the build
Host is recreated; an unknown, failed, altered or replaced result never rebuilds
automatically. The receipt contains no child output or credentials. Failed
preparation retains only a fixed diagnostic classification, numeric exit/output
counts and truncation flags, plus validated build stage/state when available.
The existing controller setup ERROR reports the same bounded fields; see
[logging](../reference/logging.md#errors). Observation does not authorize replay.

Cancellation targets only the recorded transient unit in the same owned Host.
The machine-readable `systemctl show` properties must confirm its load state,
description and transient identity before stop. See upstream
[property semantics](https://www.freedesktop.org/software/systemd/man/latest/org.freedesktop.systemd1.html)
and [systemctl show](https://www.freedesktop.org/software/systemd/man/latest/systemctl.html).
The build runtime is the remaining setup budget minus a 60-second reserve.
After cancellation, cleanup and result collection may continue for up to 60 seconds
beyond the caller's deadline; the outer unit allows 45 seconds for the CLI's existing
exact-Packer-worker cancellation. Loss of the controller or result pipe remains
recovery-required, not proof that the worker or publication disappeared.

### Initial Image recovery

After `default_image_build` fails, inspect `haco doctor` and the setup request in
the controller journal. From a controller-authorized management terminal run:

```bash
haco image list --all --json
haco image inspect IMAGE
```

Replace `IMAGE` with the exact operation's name. If normal Windows Host entry is
blocked by setup, explicit `wsl -d Hacocoon -- haco image list --all --json` runs
the same controller-backed read on the dedicated Physical Host. Do not copy or
delete ownership records to force another automatic attempt.

An administrator can correlate the private initialization receipt (by default
`/var/lib/hacocoon/initial-image/result.json`) with the exact
[Packer receipt and retained import builder](packer-base-builds.md#results-and-failure).
Check any recorded worker and import outcome before another build. If publication
and cleanup are confirmed, select that existing Image with `haco image default IMAGE`
and rerun `haco setup`. If no usable Image exists, resolve the retained operation
through the existing trusted-Host Packer recovery procedure, then deliberately
build a new named Image and select it. No automatic rollback, guessed deletion or
Policy relaxation is part of recovery. Rationale: [ADR 0116](../adr/0116-initial-development-image.md).

## Workspace ownership and Volumes

Automatic Workspaces contain independent copies of the registered repositories,
starting at each remote default branch. Registration changes affect future
creation only. The Environment records its immutable Image, Workspace identity,
Workspace ownership and optional Volume name. Git owns subsequent branch state.

`haco volume create NAME` creates empty independent data. `--container ENV` copies
that Environment's current Workspace. Select it with `open --new --volume NAME`
or `create IMAGE --volume NAME`. No extra ordinary Workspace is generated. The
fixed mount is `/workspace` (collection members retain their relative layout).
An exclusive Workspace lease prevents simultaneous use, including by stopped
Environments. There are no post-creation attach/detach operations.

`haco env delete ENV` refuses a running Environment; `-f` stops it first. Automatic
Workspace data is deleted with its owner. Explicit Volumes survive; `haco volume rm`
deletes unused data. Legacy explicitly managed Workspaces retain their old lifetime.

## Failure boundaries

A failed new creation removes newly owned data only after canonical cleanup proves
the provider instance absent. Unknown ownership or cleanup retains the reservation
and reports recovery required. A completed Environment survives start/editor
failure; its last-opened reference permits retry with `haco open`. Existing broken
Environments fail without automatic replacement or Workspace rebinding.

Ownership receipts and resource relations remain durable. No new per-step creation
progress state machine is introduced. See [lifecycle ownership](../adr/0002-environment-lifecycle-ownership.md)
and [decision](../adr/0113-unified-environment-creation.md).

## Names, execution and retries

`haco snapshot create --name NAME ENV` selects a Snapshot name. Existing Snapshot,
Image or Volume names cause an error. A shared name lock excludes concurrent
Volume creation; Incus atomically reserves Image aliases during publication.

`exec` and `env exec` run only in running Environments and return the command exit
code. `commit ENV IMAGE` publishes rootfs without Workspace/Volume data and leaves
the source state unchanged. `image tag SOURCE TARGET` adds a name for the same
Image without changing any existing Environment revision.

Failed automatic Workspace deletion retains the ownership relation to the deleted
Environment in `owned_workspace_cleanup`. Repeating `rm` retries cleanup; names
and data cannot be reused before completion. Repository registration fetches the
remote default branch on each retry. Broken Haco-owned source Git metadata is
retained in a recovery directory before reacquisition; network/authentication
failures remain errors. Collections use the existing provider inventory bound of
253 members instead of the previous eight-member ceiling.

The retired in-place preparation API cannot create new staging records. Legacy
staging metadata and exact-owner cleanup remain solely for catalog migration.

Snapshot data can open without its old Repository registration. If that source is
absent, Git broker connection remains unavailable; opening never registers a
replacement source or grants credentials from a different repository.
