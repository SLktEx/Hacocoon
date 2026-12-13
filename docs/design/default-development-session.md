# Default development session

[日本語](default-development-session.ja.md) | English

`haco repo add <URL>` followed by `haco open` is the ordinary development entry.
Open resumes the last opened Environment and starts it if needed. With no
Environments it creates one from the configured default Image, including when
no repositories are registered. New work uses `haco open --new [IMAGE]`.

[Environment creation](environment-creation.md) owns source precedence, immutable
membership, default Image persistence, Volume lifetimes and failure cleanup.
The controller catalog owns the last-opened reference. The former client-side
`~/.haco-default` preparation journal is no longer read or written. It does not
cause existing Environment data to be deleted or automatically migrated.

VS Code with Remote-SSH is the default client; `--client ssh` launches a shell.
`--client none --json` opens without a desktop client and returns Environment
metadata. Progress goes to stderr; results remain on stdout. SSH access pins the
selected Environment ownership and refuses a replaced instance before granting
access. Required permissions remain explicit; `haco approve` reviews pending
requests and `haco config --edit` changes denied Policy scopes. Open grants none.

Closing a client does not stop the Environment. Failed editor launch preserves
completed work so the same open can be retried. Existing damaged work is not
repaired or rebuilt automatically. Directory references remain an explicit
workflow for independently managed Workspaces; they do not select the default
session. See [daily use](../reference/daily-workflow.md),
[the superseded decision](../adr/0111-default-development-session.md) and
[the current decision](../adr/0113-unified-environment-creation.md).

`haco open --select` explicitly chooses an existing Environment through the same
open service and updates last-opened; ordinary open never requires a picker.

## Non-root local Git continuation

The existing Packer native fixture defines a narrower continuation check for
two sequential CLI actors. It builds a separate custom developer Base through
normal Packer build/import, using the shipped public recipe plus an explicit
Git package provisioner. Git is a prerequisite of that custom Base, not an
addition to the default Base. Only its public Git executable, shell and shared
libraries form the offline Docker image.

One private Environment has an independently owned OCI Store and Workspace.
The actors use one exact Docker container as UID/GID 1000, with no network,
a read-only root filesystem and only a new fixture-owned Workspace subtree
mounted. No management socket, host home, Git configuration or credentials are
passed to the workload. Each ordinary `haco exec` finishes before the next begins.
The actors make an initial local commit, then alternate editing and executing
small shell tests while retaining the same branch/HEAD, two modified tracked
files and one untracked file. The repository has no remote; system/global Git
configuration, hooks, signing and credential helpers are excluded.

Normal `haco env stop` and `haco env start` must retain the canonical Environment,
Workspace, immutable Base and OCI identities. Docker must remain inactive until
explicitly started, and the same existing container must be resumed. Before
another edit, the fixture compares branch/HEAD/dirty status, Git version, bounded
file hashes, UID/GID 1000 ownership (including local Git config/index), and
private home/cache sentinels. Ownership uncertainty or any failed check retains
the fixture; successful cleanup addresses only its exact container and canonical
resources. The existing per-call and parent deadlines still apply.

Acceptance requires a recorded native result for the exact checked source.
This check counts one Environment, one Docker container, at most one work
command at a time and zero AI inferences. It does not establish human VS Code
editing, Codex authentication/inference, managed checkout access as non-root or
external Git operations. The managed checkout's root-only `.git/config` and
Broker permissions remain unchanged; this is a new local repository in an owned
subtree, not a permission migration for existing user data.
