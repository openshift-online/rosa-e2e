# Documentation Index

## Operational SOPs

Tribal knowledge about how the ROSA CI ecosystem actually operates - known issues, SAPM/promotion handling, escalation and ownership, day-to-day patterns.

- [`sop/`](sop/README.md)

## CI Watcher Rotation

The canonical doc set for the weekly CI Watcher rotation - role, daily runbook, escalation SLAs, schedule.

- [`ci-watcher/`](ci-watcher/README.md)

## CI Jira References

- [`ci-permafail-ladder.md`](ci-permafail-ladder.md) - how the permafail ladder enforces ack and triage deadlines on `ci-failure` issues
- [`ci-labels.md`](ci-labels.md) - the full ROSA CI label taxonomy and triage classification labels

## Running and Debugging the Suite

- [`ci-setup.md`](ci-setup.md) - running the suite in OpenShift CI (Prow)
- [`local-testing.md`](local-testing.md) - running tests from your laptop against staging clusters
- [`fips-operator-testing.md`](fips-operator-testing.md) - running rosa-e2e FIPS specs and SRE operator e2e on FIPS clusters
- [`prow-ci-cluster-profile.md`](prow-ci-cluster-profile.md) - Prow CI account credentials and cluster profile setup
- [`trigger-prow-ci-manually.md`](trigger-prow-ci-manually.md) - triggering CI jobs manually via the Gangway API
- [`debugging-fvt-with-rhobs.md`](debugging-fvt-with-rhobs.md) - debugging FVT jobs with RHOBS CS telemetry
- [`retrieving-must-gathers-from-ci-jobs.md`](retrieving-must-gathers-from-ci-jobs.md) - pulling must-gathers and installer log bundles from failed CI jobs (Prow artifacts and hive S3)
