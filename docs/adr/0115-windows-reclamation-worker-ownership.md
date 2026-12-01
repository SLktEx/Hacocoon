# ADR 0115 — Windows ownership of reclamation workers

[日本語](0115-windows-reclamation-worker-ownership.ja.md) | English

[The native launch investigation](https://github.com/SLktEx/Hacocoon/pull/771)
observed a kill-on-close Job with both breakaway permissions disabled when
public dispatch returned Windows error 5. WSL terminates during reclamation,
so the worker must retain a lifetime independent of the initiating Host.

The Windows installer registers one on-demand Task Scheduler action per user SID
and WSL registration GUID after successful disk enrollment. It pins the installed
helper path and records the exact executable, registration and fixed worker mode.
The only runtime argument is the prepared operation GUID. The interactive user
token runs at the least privilege setting. The task has no triggers, credentials,
restart policy or queued instances. Reinstall verifies the existing principal,
effective ACL, action and settings. Windows may omit the supplied protection flag
and add an explicit user read grant when returning the descriptor. Each verification
requires full control for exactly the owner and SYSTEM, permits that extra user
read grant, and refuses inherited or foreign entries. A conflicting task requires inspection.
An unavailable task produces an installer warning after the disk binding succeeds.
In a restricted Job, reclamation checks the action before persisting an operation.
Rerunning the normal installer can complete the optional task enrollment.

The launcher selects this owner only when the immediate Job reports both forms
of breakaway disabled. Otherwise it keeps the existing detached launch. It makes
one dispatch attempt. The task worker pins its own installed executable, checks
the live same-owner pipe and revalidates the exact pending operation and enrollment
before acknowledging readiness. The launcher obtains the peer PID from Windows.
WSL termination and compaction still require the validated Linux discard result
and native checks. A lost reply or a missing interactive token leaves the
stored operation for inspection. The installer and launcher never change Job
limits or request elevation. The installed action has a fifteen-minute lifetime
limit. The worker's own ten-minute operation limit applies first.

The task name is `Hacocoon-Reclamation-<user SID>-<registration GUID without
separators>`. When permanently removing an installation, its Windows owner can
delete that exact task through Task Scheduler after verifying the action points
at the installation's helper and no reclamation is active. Existing installations
receive the task through their ordinary installer update.

- [Task security and interactive logon](https://learn.microsoft.com/windows/win32/taskschd/security-contexts-for-running-tasks)
- [On-demand action arguments](https://learn.microsoft.com/windows/win32/api/taskschd/nf-taskschd-iregisteredtask-run)
