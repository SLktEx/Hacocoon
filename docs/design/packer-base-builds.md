# Packer Base builds

[日本語](packer-base-builds.ja.md) | English

Status: implemented. The nested Incus implementation replaces the historical
ordinary-Environment Packer adapter. The real Incus E2E passed on a dedicated WSL fixture
and fresh Ubuntu hosted CI (amd64 acceptance scope). TB-scale images remain
unverified. Evidence is recorded separately in
[acceptance evidence](../status/acceptance-evidence.md#nested-packer).

## Build a reusable tool

Run in trusted `haco-host` after normal `haco setup`:

```bash
haco image build --name my-tools examples/packer
haco image inspect my-tools
haco open --new my-tools --name dev --client none
haco exec dev my-tool
```

The tool prints `hello-from-packer`. Options precede the directory.
`--name` is a new Incus publication name: at most 50 lowercase ASCII letters,
digits, dots or hyphens, starting and ending with a letter/digit. Validation
precedes worker launch. Existing saved names remain inspectable and removable;
see [publication names](base-images-and-custom-environments.md#publication-names).
The [example](../../examples/packer/base.pkr.hcl) is standard HCL2 using the real
[Incus plugin v1.0.5](https://github.com/bketelsen/packer-plugin-incus/tree/v1.0.5)
and an external `setup.sh`. Its documented shell `remote_folder` is `/root` to
avoid boot-time `/tmp` mount/cleanup races. Packer is pinned to 1.16.0 and the plugin constraint
is exactly `= 1.0.5`. `image`, `output_image`, `container_name`,
`launch_config`, and `publish_properties` follow that upstream version.

Packer, plugins, `shell-local` and local post-processors execute in trusted
`haco-host` with normal Packer semantics. HCL and plugins are trusted build code.
Provisioners run in a separate nested Incus instance. Neither that instance nor
an ordinary Environment receives Physical Host Incus sockets, state or credentials.
The Physical Host never evaluates HCL or runs plugins.

## Dependencies and source files

Normal Host setup installs the checksum-pinned amd64/arm64 Packer distribution.
It also downloads the official [Incus plugin 1.0.5 release](https://github.com/bketelsen/packer-plugin-incus/releases/tag/v1.0.5)
through the existing credential-free Host dependency path. Both the ZIP and its
single exact regular executable have fixed SHA-256 pins; the ZIP is bounded to
32 MiB and each architecture has a fixed executable size. The verified executable
is stored in a root-owned `0700` seed directory, as a single-link `0500` file.
Repeated setup verifies and reuses this same file. Foreign, writable, linked or
corrupt existing state is refused without overwriting it.

Each build verifies the fixed seed again through no-follow directory/file
descriptors, then writes an exclusive `0700` copy in its private temporary
directory. Before ordinary `init`, it runs Packer's
[`plugins install --path`](https://github.com/hashicorp/packer/blob/v1.16.0/command/plugins_install.go)
with that copy and the fixed source `github.com/bketelsen/incus`. This command
executes the verified plugin's `describe` and creates the required checksum in
that operation's private `PACKER_PLUGIN_PATH`; it does not perform remote lookup.
The seed directory is never a writable plugin search path. Copies are not hard
links, and build cleanup removes only the operation's private copy/install.

Normal `fmt -> init -> validate` and the template's plugin requirements remain.
Packer's [ordinary init](https://github.com/hashicorp/packer/blob/v1.16.0/command/init.go)
uses a matching verified local installation without another GitHub version
lookup. Other plugin sources or version constraints still use normal Packer
resolution and can fail; installing 1.0.5 does not satisfy a 9999.0.0 requirement.
No GitHub token, Host credential store, inherited proxy or other installed
plugins are copied. The local install uses the existing 120-second management
command bound and worker cancellation; ordinary Packer stage deadlines do not change.

An older Host without the seed refuses the build at `init` with a fixed private
execution diagnostic requiring normal `haco setup` before a new explicit build.
Unsafe or corrupt seed state also refuses; it never falls back to downloading
from the worker. Existing failed or uncertain initialization receipts retain
their no-replay contract. This change removes the repeated known-plugin version
lookup, not all dependency-network failures, and does not establish the cause of
earlier unclassified initialization failures.

Host setup uses the shared signed Incus LTS installer inside `haco-host`: 7.0.x,
minimum 7.0.1, with ordinary patch updates and no automatic downgrade from newer
series. Existing incompatible or foreign nested storage is refused without deletion.
Python, package tooling and Incus are Host tooling, not build-target prerequisites.

The nested daemon is local-only and uses its own `/var/lib/incus`. Setup creates
an owned directory storage pool `haco-packer` and NAT bridge `haco-packer0`;
both survive builds and repeated setup. Existing trusted-Host
`security.nesting=true` is reused without privileged mode or Physical Host mounts.
New Hosts configure it before first boot so Incus initializes nesting mounts and
AppArmor namespaces; setting it only after boot is insufficient.
Host setup also installs `nftables` for nested networking. The build profile sets `security.idmap.size=65536` to bound the UID/GID range delegated to its unprivileged nested instance.
Image compression is `none` for the existing uncompressed archive import contract.
Each build creates an exclusive, randomly identified Incus project with private
images/profiles and an ownership property.

The CLI stages at most 128 regular files totaling 512 KiB; at least one root
`.pkr.hcl` is required. Hidden entries are skipped; unsafe paths, links, special
files and oversized contexts are rejected. These trusted scripts run on the Host,
so do not put credentials in build contexts. Linux/WSL is the supported entry.

The template receives `HACO_PACKER_BUILD_ID`. It must write that value to the
output image property `user.hacocoon.packer-build`; exactly one private container
image must match. Packer variables retain ordinary HCL/`auto.pkrvars.hcl` semantics.
Choose the source image in HCL. `--from` and `--builder` belong to JSON definitions.

There is no configured image-size cap or overall deadline by default. Use `--max-image-size 2TiB` to impose an optional cap, or `--max-image-size unlimited` to state the default explicitly; `haco image import` accepts the same option. Explicit caps apply to export, upload and controller validation. Signed file-offset representation and filesystem/storage capacity still apply. Transfers use bounded memory and do not load the image all at once. The import Env root disk quota scales to twice the artifact size with a 64 GiB minimum; if that exceeds Core's finite quota representation, only the disk uses its existing unlimited mode. CPU, memory and PID budgets remain finite. Disk-full errors retain the existing failure/recovery semantics. TB-scale image duration and disk consumption remain unverified.

## Artifact and publication

`fmt -> init -> validate -> build` runs in a bounded systemd service/cgroup in
`haco-host`. The worker verifies the nested project owner and image fingerprint,
exports the native unified container image, and records its size, SHA-256 and CPU
architecture. Packer's exit status is insufficient: the worker positively checks
instance absence, then deletes exact image fingerprints in its owned project and
removes that project and temporary context before starting import.

The CLI uploads the artifact through the existing bounded `base.import` stream.
The controller checks the operation ID, digest, size and supported local CPU,
captures the complete input, and reuses native archive validation, ownership,
resource limits and the canonical Base import/publication lifecycle. The temporary
ordinary import Env is not a Packer runner. The controller consumes only an image.

The existing immutable revision and alias contract is unchanged. Old Environments
keep their pinned revision; a successful rebuild selects a new revision only for
future Environments. JSON definitions remain a separate build path.
See [Base archive import](base-images-and-custom-environments.md#import-a-container-image-archive).

The existing native Packer test checks the seed supplied by normal setup, builds
and rebuilds through the ordinary CLI, and verifies the same seed identity/hash
after each operation's plugin directory has been removed. Its unavailable-version
negative case continues to require `init` failure and preservation of published
Bases. Filesystem regressions separately reject missing, linked, foreign,
oversized and corrupt inputs and prove that modifying one private copy changes
neither the seed nor another build's copy. These checks do not claim native
acceptance until the corresponding real-host run completes.

## Results and failure

Each attempt has a durable private receipt under
`/var/lib/hacocoon-packer/builds/<build-id>/receipt.json`. It records the exact
Base name, nested project, image fingerprint, artifact digest/size, stage and controller
import builder `build-<build-id>`. Native publication records this builder name as
`build_environment` in `haco image list --all --json`, retaining correlation even when a
completed import loses its reply and removes its temporary Env. This is diagnostic
metadata; deletion still requires the existing fingerprint and immutable build-instance identity. `--json` reports state and retained identity.
No source, subprocess output or credentials enter controller logs.

Existing import receipt writes also retain the fixed `import_step`: `request`
before calling the importer and `cleanup` after a validated ready reply. A failed
or unconfirmed importer reply adds `import_error`, classified only from known
typed errors/status codes; arbitrary error messages remain excluded. These fields
add no persistence after validation refusal and no extra import or cleanup call.
A request marker denotes intent, not controller acceptance. A missing field is
unobserved, and an imported receipt does not prove transport cleanup completed.
The bounded CI projection and its read-only ownership checks are defined in
[logging](../reference/logging.md#errors).

Invalid HCL, initialization/plugin/provisioner failure, cancellation, export
failure or nested cleanup failure never starts import. Unknown mutation results
retain the receipt and resources as recovery-required. Interrupted upload or an
unconfirmed import reply retains the artifact and exact controller identity;
there is no automatic retry, alias rollback or guessed resource deletion.

After confirmed import, transport cleanup removes only the exact operation's
artifact and receipt. As with existing archive import, a complete published Base
survives a subsequent cleanup failure; that outcome is reported as
recovery-required, never success. Native publication uncertainty retains the
canonical image/build evidence. A lost acknowledgement cannot prove the pointer
did not move; inspect the receipt and native image rather than replaying import.

Packer stages and image export have no wrapper deadline. The worker cgroup kills
descendants on exit; a canceled CLI requests stop of its exact service. Bounded
management, stalled-I/O and cleanup waits remain. If the caller is killed abruptly, the worker
may continue: inspect the exact receipt and service, and stop that service if
needed. Durable evidence does not authorize speculative resource deletion.

[ADR 0114](../adr/0114-trusted-host-nested-packer.md) supersedes ADR 0089.

## Offline project self-build acceptance

The existing native `TestRealIncusPackerBaseBuildE2E` uses its shipped Base,
ordinary Workspace, owned OCI Store and locally assembled shell image to build
Hacocoon's actual `cmd/haco` and run `internal/core` tests. Docker runs as UID/GID
1000 with no network, read-only rootfs/source/SDK, no capabilities or management
sockets, and a separate writable output/cache/temporary directory. The existing
three-minute guest command and 60-minute fixture budgets remain unchanged. This
is project tooling supplied to a normal Environment, not additional Base setup.

Before running that existing native test on a disposable Linux/amd64 Incus host,
prepare a new private input directory from a clean checkout:

```bash
python3 tools/prepare-oci-runtime-fixture.py --project /tmp/haco-project-inputs
export HACO_E2E_SELF_BUILD_ASSETS=/tmp/haco-project-inputs
```

The helper archives Git-tracked files from the exact checkout commit, excluding
`.git` and untracked files. It vendors the recorded public Go dependencies through
the public Go proxy/checksum service using the installed Go tool and a private,
credential-free environment; replacements, exclusions and changed dependency
locks are refused. The Linux/amd64 Go 1.26.12 distribution is fetched from its
official URL and checked against its fixed SHA-256. No Host home, Git config,
credential store or build cache is copied. Links, sparse/special files and unsafe
archive paths are refused; each archive is at most 128 MiB, at most 50,000 entries
and at most 768 MiB expanded. A fixed manifest identifies the source commit and
all three input digests. The native fixture copies only verified regular,
single-link inputs into its private staging directory and checks their hashes
again inside the owned Environment before extraction.

Preparation and the guest Workspace each require 4 GiB available space at the
time of observation; this is a conservative margin, not reserved capacity or a
hard disk quota. Docker limits this command to two CPUs, 2 GiB RAM and 256 PIDs.
Success requires an actual binary plus executed, passing core tests, with output
owned by UID/GID 1000; only binary/test-receipt hashes and the test count are
reported. The same hashes and ownership are checked again after the existing
Environment stop/resume without rebuilding. The
existing exact Environment/Workspace/Store cleanup owns all guest artifacts.
Remove the exact input directory after the test. Failed native resources retain
the existing diagnostic/cleanup behavior. A local helper/unit-test pass does not
prove native self-build, CLI detachment, Codex inference or human/AI handover.
