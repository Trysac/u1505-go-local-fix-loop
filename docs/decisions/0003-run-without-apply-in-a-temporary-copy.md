# Run without --apply in a temporary copy

Status: accepted (generated, pending human review)

## Context

Without `--apply` the repository must not change. If the edits are only recorded, the checks see the
same files in every round, so a run can never succeed and the later rounds repeat the first one.

## Decision

Without `Apply`, copy the repository to a temporary folder, run the whole loop there and delete the
folder at the end. `applied` stays `false` in the report.

## Consequences

A dry run gives the same result as a real one, including files that the checks write. It costs the
time and disk space of a copy. Checks that use absolute paths still reach the original files.
