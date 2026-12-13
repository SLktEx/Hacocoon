# ADR 0116: Prepare the initial development Image during Host setup

Status: accepted

[日本語](0116-initial-development-image.ja.md) | English

A fresh installation selected a raw Ubuntu Image. Ordinary SSH setup then had to
download OpenSSH inside an Environment, where default-deny Policy correctly blocked
that download. Requiring package exceptions before the first editor connection
made the default development path incomplete.

Reuse the shipped OpenSSH recipe and the trusted-Host Packer/import boundary from
[ADR 0114](0114-trusted-host-nested-packer.md). Initial Host setup performs one
resource preparation after tooling is ready and selects its published Image only
if the preference is still empty. It does not recursively enter Host setup, alter
the reserved raw-image mappings, or grant Environment network permissions.

Reuse the Host recipe's private atomic store and lock for the operation intent.
Record a random operation-specific Base name before launch, so normal operator
builds using the shared recipe name cannot have their alias overwritten. Reuse a
successful immutable publication after preference-write failure, but refuse an
unknown attempt or a replaced Image. Existing defaults and a concurrent explicit
choice win over initialization.

The setup-owned outer transient unit gives the build the remaining setup budget
minus a cancellation reserve. Bounded cleanup and result collection may continue
after the caller's deadline. This lets the CLI cancel its exact Packer worker
without changing ordinary Packer duration defaults.
Neither worker exit nor a missing reply proves publication or cleanup. Retain
uncertain evidence for the existing explicit recovery path.

Rejected: automatic Policy exceptions, installing packages in test fixtures to
hide product gaps, Physical Host HCL execution, shared friendly-alias replacement,
automatic retries after unknown publication, and a new job API or second Base
catalog. Successful managed-Base build tests do not establish fresh Windows SSH;
that requires the ordinary default Image/open/SSH path with unchanged Policy.

The [creation contract](../design/environment-creation.md#initial-image-preparation)
owns behavior, recovery and limits.
