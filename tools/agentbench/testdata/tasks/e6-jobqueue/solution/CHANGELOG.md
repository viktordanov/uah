# Changelog

## Unreleased

- Add --max-attempts to jobq run.
- Retry delays grow exponentially with jitter, capped by --max-backoff.
- Jobs that use up their attempts move to the dead state.
- Rename Task to Job.
- Fix a race where two workers could claim the same job.
- Add jobq stats.
