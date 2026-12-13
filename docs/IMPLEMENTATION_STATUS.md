# Implementation status

Issue #728 candidate: unified `open --new` / stopped `create`, configurable default Image, creation-only Volume binding and Snapshot Image capture. See [creation](design/environment-creation.md). Local repository checks and scoped Incus/Windows validation are recorded in [acceptance evidence](status/acceptance-evidence.md#unified-creation-local); this is not release-wide acceptance.

[日本語](IMPLEMENTATION_STATUS.ja.md) | English

The current milestone position is **v0.69**. See [versioning and release status](status/versioning-and-release-status.md) for numbering authority and history.

This page describes current code reality in this checkout; the integration section distinguishes verified main checkpoints from PR changes. Start with the [getting started guide](guides/getting-started.md) to use Hacocoon. [Acceptance evidence](status/acceptance-evidence.md) owns commit-bound real-host passes, failures and skips; the [roadmap](status/architecture-and-roadmap.md) owns remaining development direction.

**States:** implemented, partial, planned (not implemented), deferred (postponed). Repository implementation does not imply acceptance on every Host or provider.

| Feature | State | Available scope, limits and remaining work |
|---|---|---|
| [Default development session](design/default-development-session.md) | implemented | Shared creation with configured default Image, last-opened continuation and immutable membership. Fresh setup prepares the managed OpenSSH Image through normal Packer/import while preserving existing choices and default-deny Policy. Unknown initialization is retained without automatic replay. Empty registration is supported. [Fresh default-deny Windows SSH passed](status/acceptance-evidence.md#current-practical-acceptance) in hosted CI using guest root; user-PC and non-root human/AI handover remain unverified. |
| [Experimental VS Code](reference/experimental-vscode.md) | implemented | Shared YAML subtree editor/file/JSON commands, Env Remote settings and age/pre-release/exact-version extension resolution, including dependencies. Stable desktop, default server paths and Linux x64/arm64 only; live Marketplace/editor and Windows/WSL acceptance pending. |
| [Standard Host tools](design/trusted-host.md#standard-host-tools) | implemented | Normal local setup supplies Git/gh and pinned containerd/nerdctl/BuildKit before user recipes, using managed OCI data and Host-local sockets. Repeat setup preserves data. Released Windows installer, arm64 runtime and custom existing-installation acceptance remain separate. |
| [Daily entry / setup diagnostics](reference/daily-workflow.md) | implemented | Bounded setup stages and correlation IDs on stderr, final-frame validation and exclusion through disconnect; noninteractive confirmations do not wait. Dedicated Linux acceptance does not establish Windows default-entry/IDE acceptance. |
| [Workspace path entry / forks](design/workspace-workflow.md) | implemented | Explicit repository preparation, owner-pinned path reopen and stopped independent Git/OCI data forks through canonical lifecycle. Recovery-required copies retain ownership; Windows automatic entry and large-repository performance remain unverified. |
| [TCP/UDP development connections](design/network-connections.md) | implemented | Explicit guest loopback listeners, source-generation-bound Policy/approval, optional rule expiry and active revocation. Existing HTTP/SNI and source guards remain. Dedicated provider acceptance is scoped; outbound Internet/VPN and full Windows UI remain incomplete. |
| [Installation / Host](guides/installation.md) | implemented | Ubuntu 26.04+ / dedicated WSL 2, controller-backed setup and doctor, persistent trusted `haco-host`. Native Ubuntu retains its login shell; no native Windows `haco.exe`. Managed-user preparation tolerates a validated pre-existing non-root access group. Native interop/ordinary entry have candidate-bound packaged Windows CI evidence; wider installations remain separate. |
| [Repository / Workspace](guides/git-workflow.md) | implemented | Register branch-independent sources; create independent managed copies and collections. Exclusive leases survive stop. Selected membership in independent forks and checkout/linked-worktree input are implemented; in-place membership editing is unsupported. Repeated registration refreshes remote default branches and can retry owned source preparation; existing Environment data is never repaired automatically. |
| [Environment lifecycle](guides/data-lifetime.md) | implemented | Managed/external Workspace creation, status/list, stop/start/delete. Automatic Workspace and its Store are deleted with their Environment; explicit Volumes and legacy independently managed data survive. Ownership ambiguity blocks release. `switch-base` is disabled/on hold. |
| [SSH / editor](design/client-and-interactive-access.md) | implemented | Repeatable key/config setup, last-opened `haco open` continuation, pinned portless SSH through ProxyCommand and controller UDS, default VS Code or `--client ssh`; proxy environment is automatic. Missing OpenSSH tools are explicitly refused before grant reservation; setup does not install packages. Other service/init systems and non-root identities remain outside the current contract. Broader IDE/Windows and AHP acceptance remains client-dependent. |
| [Interactive terminal sizing](design/controller-client-transport.md#interactive-terminal-dimensions) | implemented | Host/Env shells carry initial dimensions and bounded, separately negotiated resize controls; Linux uses a private raw PTY. Component/real-PTY tests cover editing, resize, bytes, exit and restoration. Installed Incus/Windows/WSL acceptance remains pending. |
| [Ordinary Git](guides/git-workflow.md) | partial | Branch-independent `repo add`, optional Workspace branch selection, sanitized clone/fetch progress on stderr and request-lifetime cancellation. All-head fetch with independent per-ref read checks; one new branch or existing fast-forward push with fixed-content approval. Clone/fetch grants no push authority; main remains reviewable. Exact old/new remote observation reconciles a dispatched push without replay. Fetch reuses verified ancestor history; existing-target push omits the available old history. New-target push reuses one available advertised ancestor through a fresh exact-ref read. Multi-head fetch streams each pack in sequence with bounded buffers and a finite 16 GiB per-pack limit; a final receipt and successful object import are required. LFS/submodules, force/deletion/multi-ref and general recovery remain limited or unsupported. Native authenticated use and large repositories need separate acceptance. |
| [Policy / configuration](reference/configuration.md) | implemented | Revision-bound inspect/edit, exact request approval and saved scopes. Deny precedes require-approval, then allow. Broader provider/desktop acceptance is separate; failed notification delivery never grants permission. |
| [Network / DNS](design/egress-authorization.md) | implemented | Controller-owned Standard proxy, Incus lower-layer direct-egress guard and trusted source-bound DNS. Resolve and connect permissions are separate. Per-Env host/backend/disabled selection survives snapshot/copy/import; client loopback TCP forwarding uses controller streams. A read-only kernel source-guard observer exists; full packaged Windows and spoofed-packet acceptance remain separate. VPN/NRPT, restart combinations and broad supported-Incus acceptance remain incomplete. |
| [Setup recipes / preview](design/project-setup.md) | partial | Host recipes apply once per incarnation with explicit script-only retry and private output/exit receipts; Environment Workspace setup, approved restricted HTTP preview and scoped doctor are implemented. Recreation/cancellation, default-browser and wider application acceptance remain. |
| [Persistent OCI](design/persistent-oci-store.md) | partial | Automatic per-Workspace Store initialization/reuse, exclusive attach and independent stopped copies; optional `--no-oci`. Host area copy boundary and bounded completed-copy recovery exist. The managed Base recipe installs Docker with a private containerd and explicit guest startup. [Installed Ubuntu CLI copy/deletion/recreation and opt-out passed](status/acceptance-evidence.md#installed-oci-cli). [Docker 29.10.2 offline UID 1000 execution and explicit stop/resume passed](status/acceptance-evidence.md#current-practical-acceptance); snapshot/copy runtime compatibility and broader versions remain unverified. |
| [Base build](design/base-images-and-custom-environments.md) | implemented | Definition-driven build, logical identity/revision inspect and reviewed image cleanup. Explicit uncompressed container archive import shares publication/cleanup. Base selects initial rootfs; it is provenance, not a retained filesystem dependency of snapshots. |
| [Packer Base build](design/packer-base-builds.md) | implemented | Trusted haco-host Packer 1.16.0 and pinned Incus plugin 1.0.5 use nested Incus, native export and canonical Base archive import. Build receipts retain uncertain results. Real WSL/Incus and fresh Ubuntu hosted CI build, import, immutable rebuild, Env execution and failure E2E passed; TB-scale images remain unverified. Size/duration have no configured default cap; explicit size limits remain optional. Acceptance targets amd64. |
| [Cache generations](design/cache-generations.md) | partial | Host-configured creation-time enrollment, stopped whole-area collection, independent CoW reuse, history/positive-completion recovery/source clear and reviewed Env-local emptying. Snapshot/copy/transfer preserves uncollected data. Enrollment is creation-only by design. PR #737 implements failed/interrupted collection-copy cleanup after exact operation termination, with recover retry and source preservation. Missing operation receipts remain owned; giant performance is deferred. |
| [Snapshots / restore / copy](design/environment-snapshots.md) | implemented | Running/stopped managed Workspace/OCI capture with an ordinary generated Image; `open --new --snapshot` creates a new Env and fresh authority. Component inspection reports presence, references and retry guidance when deletion fails. External Workspace capture, in-place replacement and arbitrary live application consistency are unsupported. |
| [Retained-object cleanup](guides/data-lifetime.md) | implemented | Reviewed Workspace, built Base, whole Store and source-repository deletion; references/native children protect retained objects. Positive absence is required before releasing ownership. |
| [Individual OCI images](design/oci-image-deletion.md) | partial | Attached, Host and detached nerdctl image list/delete, including reviewed unused candidates. Detached delivery is Linux amd64 only; [bounded installed Ubuntu Host/detached operations passed](status/acceptance-evidence.md#installed-oci-cli). Attached guest execution, Windows and detached Docker remain incomplete. |
| [Storage / reclamation](design/storage-reclamation.md) | implemented | Incus-owned Btrfs pool (`compress=zstd:3`), managed rootfs/data routing and enrolled Windows/WSL reclaim with measured CI recovery. Absent current history yields a read-only no-result response; malformed history still fails. Bounded bilingual preparation/launch diagnostics are implemented. The dedicated local start failure and real interrupted-worker acceptance remain separate. |
| [Environment export/import](design/environment-transfer.md) | partial | Stopped managed bundle, verified Linux delivery, installed controller and Windows projected-file route; one managed cross-WSL fixture and stopped containerd image/writable-data transfer accepted. Not live migration or a whole-installation backup; imported authenticated Git and broader runtime consistency remain incomplete. |
| [Evacuation / replacement](guides/data-evacuation.md) | partial | Read-only inventory includes current schema17 named data, generation references, pending lifecycle receipts and saved Git bindings; explicit ordinary-tree archives exist, including isolated failed-snapshot fixtures. Native Incus export/import accepted two split images; unified images/new-Env boot are unverified. Named current-data selection and aggregate restored-tree comparison are implemented as checkout maintenance helpers. Actual operator selection, independent retention and restored development remain unverified. Old-version reconstruction/replacement is excluded from current M0–M5. |
| [AWS S3](design/aws-operations.md) | partial | Approved bounded listing and verified object download, including source-bound guest requests. Repository and synthetic native tests exist; authenticated real AWS acceptance was skipped. This is not an EC2 Environment provider. |
| [Notifications / client APIs](reference/interaction-events.md) | implemented | Minimized events and optional adapters. VS Code GUI and Windows notification pages complete explicit answers through common review/Policy; opening alone never answers. Fresh installed GUI/human answers and Linux activation remain unverified; native/component evidence is scoped separately. |
| [Seed retirement](design/oci-seed-and-cow.md) | implemented | Seed runtime/build/harvest/catalog/sampling/recommendation and its old image deletion/re-enable state are removed. Current Base, managed images and OCI Stores remain; optional Docker integration is independent. Old-version compatibility/migration is out of scope. |
| [Cloud / registry / management UI](status/architecture-and-roadmap.md) | deferred | Concrete cloud Environment provider, mandatory local registry, management UI, simultaneous writable Store sharing and live migration are not current features. Provider seams and explicit future directions remain. |

Canonical lifecycle finalization releases ownership only after complete provider
deletion, including source-guard cleanup. Status reports retained-but-absent or
incomplete runtimes as recovery-required. Independent catalog mutation APIs were
removed; internal maintenance execution shares bounded cleanup and ownership outcomes. Incus rootfs
import accepts SDK architecture aliases while retaining the two supported CPU
families. See [lifecycle ownership](adr/0002-environment-lifecycle-ownership.md)
and [transfer](design/environment-transfer.md#incus-architecture-names-in-rootfs-archives).

Standard egress accepts Policy-authorized private/global-unicast destinations
while retaining Physical Host loopback refusal, pinned DNS and Environment-local
localhost bypass. Failure logs distinguish DNS lookup/empty answers, address
refusal and dialing. Component tests cover the change; installed private-network
and guest localhost acceptance remain separate. See
[egress authorization](design/egress-authorization.md).

## Verification boundary

Accepted main `bbffb4b0` has [source-bound hosted evidence](status/acceptance-evidence.md#current-practical-acceptance)
for fresh default-deny Windows SSH, separate-Environment VS Code use, 20 offline
command Environments, a 10 GiB Workspace, pinned plugin seed reuse, detached Docker
workloads and non-root Docker self-build artifact retention. Its #791 candidate
passed 43 checks/five workflows; main's own push separately passed 32 checks/four
workflows. AI inference remains zero. Later candidate `10e68c2d` passed all 12
Windows jobs but [failed storage observation and local-Git cleanup](status/acceptance-evidence.md#local-git-storage-failures):
40 checks passed and three failed. It does not establish completed Git handover.
Follow-up fixture corrections still require new-source native acceptance. Earlier
candidate failures remain recorded. User-PC acceptance, same-owner human/AI
handover and formal v0.69.0 release remain incomplete.

Implemented: Windows private notification launches own their descendants from
process creation. Failed readiness releases its launch reservation only after
confirmed tree cleanup. The native regression reproduced surviving descendants on
`63bc41d1`; `aec8d4bc` passes it and a local installed read-only WSL handshake.
This is not proof that all earlier intermittent attached-disk/tunnel failures are
resolved. See [the ownership decision](adr/0110-private-windows-process-ownership.md)
and [scoped evidence](status/acceptance-evidence.md#private-windows-launch-descendants).

Implemented: [Incus 7.0 LTS installation](design/installer.md#incus-package-baseline)
is shared by Ubuntu, Windows/WSL and both native CI setup paths, with patch updates
and actual-server version validation. Doctor reports unsupported servers; 6.0
fallbacks remain best effort. Vendor daemon recognition and anonymous volume
export preserve ownership checks. [Acceptance evidence](status/acceptance-evidence.md#incus-lts)
separates the successful integrated candidate from this main-targeted extraction.

Use the [CLI reference](reference/cli.md) for commands/defaults and [configuration reference](reference/configuration.md) for settings.

CI distinguishes repository tests, real Incus substrate tests and packaged installation acceptance. Missing prerequisites for real AWS, private registries or desktop sessions are skips, not passes. Authority, leases and cleanup failures follow the [failure matrix](reliability/failure-injection-matrix.md) and owning designs.

Old development diaries remain in Git history. Decision-relevant unique evidence and unresolved failures are consolidated in [acceptance evidence](status/acceptance-evidence.md).

## Main integration and development candidate

Implemented in the current candidate: shared Incus signing-key retrieval tolerates
bounded transient connection failures before changing APT state. At `1054688e`,
Windows installation, native tunnel cleanup and public reclamation passed, but
Incus standalone setup failed to connect to the key source before product tests.
At `a0303de9`, the corrected Incus and Ubuntu paths passed, but Windows public
reclamation again refused an attached disk and successfully resumed WSL.
Read-only process-start observations now complement periodic diagnostics; this is
not yet a root-cause fix. These failures and the remaining acceptance are kept in
the [acceptance record](status/acceptance-evidence.md#incus-key-download).

Optional `haco base build --builder <env>` is **implemented in this checkout**
([#705](https://github.com/SLktEx/Hacocoon/pull/705) tracks main integration). It permits ordinary administrator communication rules to name the build
target in advance, while canonical creation still refuses an existing Env and uses
fresh temporary ownership. The shared name validator replaces duplicate validation.
No Policy edit or implicit approval is added. Named builders apply to JSON definitions; [Packer](design/packer-base-builds.md) chooses its nested source in HCL.

The current-data selection follow-up ([#703](https://github.com/SLktEx/Hacocoon/issues/703))
is **implemented in this checkout**
([#704](https://github.com/SLktEx/Hacocoon/pull/704) tracks main integration): the maintenance helper names
required data, preserves retain/recreate/exclude decisions and aggregates existing
restored-tree comparisons. Unreviewed categories, missing manifests and failed
items stay visible. See [usage and limits](guides/data-evacuation.md). It does not
complete actual current-data selection, independent retention, guest-owner or
authenticated development acceptance, and is not an installed `haco` command.

Previous main checkpoint `e4d99700` / [#699](https://github.com/SLktEx/Hacocoon/pull/699) integrates
#689–#693 and #696–#698 on top of #687/#688. Restored-tree comparison,
Japanese reclamation results, bounded SSH failure classification, latest-ready
restore by source environment name, incremental Git history reuse and sequential
multi-head fetch are on main. Catalog-scoped lifecycle locks and the virtual-disk
observation lifetime correction are also integrated; see [ADR 0105](adr/0105-catalog-lifecycle-locks.md)
and [ADR 0103](adr/0103-virtual-disk-observation-lifetime.md).

The exact #699 head `51ba4f24` passed all five workflows. Packaged Windows
installation, SSH/editor/forwarding, retained Workspace/OCI/snapshot restoration,
public reclamation and native notification ownership/refusal routes passed.
Actual allocation recovered 2,840,592,384 bytes while virtual capacity remained
unchanged. This does not erase earlier Windows failures or resolve the dedicated
local enrollment observation; [acceptance evidence](status/acceptance-evidence.md)
preserves their scopes. The small restored-tree comparison is not all-current-data
or huge-repository acceptance.

[#700](https://github.com/SLktEx/Hacocoon/pull/700) adds shared English/Japanese
Host/project setup outcomes and next actions, preserving raw script output,
explicit replay, diagnostic values and vertical help. It is integrated through #701 on main; local full checks and normal package generation passed.
[Overall language coverage](reference/cli-language.md) remains partial.

Person-dependent login, notification clicks and fresh VS Code answers are
post-release checks and do not block main integration of implemented work with
successful CI. Candidate, main and published artifacts remain distinct; no new
release was created. Performance/additional strict validation and excluded
old-version reconstruction are separated from current data retention in the
[M0–M5 roadmap](status/architecture-and-roadmap.md).

Main #701 includes English/Japanese registration,
revocation, rule and listener outcomes with unchanged machine results and
permission semantics. This completes another M1/M3 presentation slice; installed
acceptance and overall CLI language coverage remain separately tracked.

Configuration inspection/save and recovery guidance also use shared bilingual
presentation on main through #701. Revision-bound edits, Policy values and
JSON are unchanged; display failure never retries an edit.

Main `f225e5c1` / [#701](https://github.com/SLktEx/Hacocoon/pull/701)
includes #700 setup guidance, network/configuration guidance and a correction
to the installed TCP fixture's readiness timing. All five exact-head workflows and installed Windows acceptance passed; person-dependent checks remain post-release. #700's two distinct Windows failures remain in
[acceptance evidence](status/acceptance-evidence.md#forwarding-fixture-readiness-correction).

Main `6cdfe5d0` / [#702](https://github.com/SLktEx/Hacocoon/pull/702) replaces whole-pack base64 with bounded
binary frames on both existing transport boundaries. It removes the 32 MiB
single-pack restriction, retains separate exact-ref push approval and checks a
final byte-count receipt. Local real Git over 32 MiB and full repository validation pass.
All five exact-head workflows passed, including the ordinary Windows installation,
SSH/editor, reclamation and notification route. Actual large Git through Incus and
person-dependent acceptance remain separate. See [ADR 0106](adr/0106-streaming-git-packs.md).

Ordinary SSH/editor entry now uses shared English/Japanese selection and result
notices in this checkout. Invalid preview options give corrective guidance before
Workspace preparation; fresh packaged desktop acceptance remains separate.
Long command names remain separated from their help explanations in both languages.

The current candidate coordinates native notification peer startup with WSL
reclamation through a shared Windows reservation. Exact disk/installation checks
remain; external clients can still keep disks attached. Component/native tests
passed. Exact head `7e5971b5` also passed installed Windows reclamation and the
retained Workspace/OCI/snapshot cycle, recovering 2,772,434,944 allocated bytes.
The integration with main's new directory layout is being validated separately. M2/M3 real-use
acceptance is assigned to the user and remains unperformed until reported.

## Repository layout and retired CLI

The product entry is `cmd/haco`; implementation locations are in the [repository map](../CONTRIBUTING.md#repository-map). `hacoq`, its direct GitHub capability and Docker status/prepare commands are removed. Current Git/OCI and client helpers remain. Native Ubuntu has controller-backed management commands but no product interactive trusted-Host shell command. Windows login entry remains. See [the decision](adr/0107-responsibility-layout-and-cli-retirement.md).

Repository registration is branch-independent through `haco repo add`; initial
branch selection belongs to Workspace creation. See [Git semantics](design/git-and-github-capability.md#branch-independent-repository-registration).

## M1 daily-use follow-up

Implemented in this checkout: shared Japanese/English pending-approval, preview and experimental VS Code notices, plus vertical help and readiness guidance in haco-vscode. Help succeeds without preparing an Environment; invalid flags remain errors. JSON and approval decisions are unchanged. This builds on main 68c539c1, including Windows review cleanup in #721. Full CLI localization and packaged human acceptance remain partial; see the [language contract](reference/cli-language.md) and [M1 roadmap](status/architecture-and-roadmap.md).

## M2 local Git recovery

Implemented in this checkout: Environment doctor reports local Git wiring and explicit `--fix` reuses the canonical connection operation without upstream access or Policy changes. `haco git connect` is retired from the product CLI. Git-less/offline, stopped and unknown state remain distinct. [Git contract](design/git-and-github-capability.md#local-git-diagnosis-and-repair) owns the scope and limitations. Human authenticated Git/GUI acceptance remains pending.

Reclamation now retains a separate fixed-category Windows resume failure and numeric code after a primary compaction failure. Ordinary status and CI can report both; this diagnostic improvement does not resolve the existing installed `compact_attached` failure.

PR #737 removes PowerShell JSON-cmdlet autoload from native toast input decoding; notification ownership, restricted environment and deadlines remain unchanged. Installed validation is tracked in acceptance evidence.
