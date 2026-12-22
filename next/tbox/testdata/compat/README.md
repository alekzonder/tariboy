# Standalone image fixtures

- `v4-basic/` exercises a standalone build, launch and skill execution.
- `skills/` and `skills-lock/` pin the skill tree and installer hashes.
- `runtimes.txt`, `skill-categories.txt` and `capability-name.txt` describe the shared image contract.

Run `bash scripts/shared-images-test.sh` from the workspace root to check
digest agreement and offline OCI transfers using freshly built binaries.
