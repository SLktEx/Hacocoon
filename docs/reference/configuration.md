# Approval configuration

## Development approval mode

On the trusted Host, use `haco config --edit` and set `"approval_mode": "interactive"` inside `policy` to restore review for subsequent requests. Use `haco approve --list` and `haco approve` for manual review. Notification visibility is separate.

Omitting the field or selecting `"development"` automatically allows the effective `require-approval` decision after rule precedence, including existing saved choices and a require-approval fallback. Review the scope before upgrading, especially for Git pushes, network access and AWS. Denials, missing-file denial, audit and pre-execution rechecks remain in force. Automatic decisions do not write saved choices or resolve already queued requests.

For optional editor settings and extensions, see
[Experimental VS Code configuration](experimental-vscode.md).

Status: **implemented; configuration round-trip passed installed GHA at 2584ec6**.

Run these commands in the trusted Linux/WSL Host:

```bash
haco config
haco config --edit
```

The first command prints the current revision and Policy in readable text; use
`haco config --json` for a machine-readable snapshot. The second
edits that same document using `VISUAL`, then `EDITOR`, or `vi` when neither
is set. Edit `policy`; keep `revision` unchanged. This requires no new argument
for ordinary approval or Git operations.

For file-based editing:

```bash
haco config --json > configuration.json
# Edit policy inside configuration.json, preserving revision.
haco config --file configuration.json
```

Add `--json` to the apply command when a script also parses the saved receipt.

`policy.rules` contains administrator rules and `policy.saved_decisions`
contains choices saved by ordinary approval. Both participate in the same
matching rules: deny, then require-approval, then allow. Removing a saved choice
does not remove an administrator restriction. A saved Environment choice binds
to its creation identity; global choices explicitly use `environment: "*"`.

Inspection, successful save and recovery guidance use the shared English/Japanese
presentation. `--json`, Policy values and revision checks are language-independent.
Unconfirmed saves direct you to inspect current settings before retrying; an
edited file remains available on failure. A successful save does not revoke
existing connections. Display failure never retries an edit or grants permission.

Git rules keep repository, remote, ref and fast-forward update kind fixed.
See [Policy semantics](../design/policy-and-capability-foundation.md) and
[Git workflow](../guides/git-workflow.md).

Edits apply to subsequent requests without restarting the controller. Existing
connections are not revoked. In-flight operations still have their normal
pre-execution Policy check.

A concurrent saved approval or configuration edit invalidates an older snapshot.
Read the latest configuration, review the differences and reapply your intended
edit; there is no automatic merge or retry. Failed editor work is retained and
its path is reported. Successful output means persistence and completion audit
both succeeded. After any ambiguous error, inspect current configuration before
retrying; a write may already have completed.

The protected Physical Host `/var/lib/hacocoon/policy.json` remains the single
source. Raw administrator edits must coordinate with its `.policy-save.lock`
or be made while the controller is stopped. The ordinary command does this
coordination automatically. An already malformed or unsafe on-disk Policy is
refused and requires administrator repair; the command does not discard or
replace unreadable rules with defaults. Policy details are not notification
payloads. See [ADR 0027](../adr/0027-revision-bound-policy-editing.md).

Repository tests cover stale edits, simultaneous approval saving, unsafe files,
malformed input, pre/post-write audit failure and next-request behavior. Shipped
CLI/controller E2E covers inspect, editor, file apply and conflict refusal.
These tests do not establish installed Windows/WSL acceptance.


## Acceptance

Installed round trips passed at `2584ec6` and `71dbb4f`. The original empty-array display failure and unresolved earlier preview/doctor failure are retained in [acceptance evidence](../status/acceptance-evidence.md#development). Repository tests and installed results remain separate.

Rules may specify an optional RFC 3339 `expires_at`. At that deadline the rule
stops matching; remaining rules and default policy still apply. Malformed values
fail loading. See [rule lifetime](../design/policy-and-capability-foundation.md#rule-lifetime)
and [active connection cancellation](../design/network-connections.md).
