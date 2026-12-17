# Public diagnostics

Construct a finding with trusted operator-facing text. Add internal errors
only as causes. Join independent findings with `errors.Join`.

```go
return diagnostickit.New("image.prompt_not_found", "Prompt file does not exist").
    WithFile("Tariboyfile.yaml").WithField("prompts[0].file").
    WithDetail("path", "./role.md").WithHint("Create the missing file.").
    WithCause(err)
```

`Public(err)` walks wrappers and joins, stops at each finding and returns
detached copies. Unknown errors yield no findings. Callers supply a safe
fallback. The walk visits at most 128 errors and emits up to 16 findings.
JSON uses the same projection. Keep messages, hints and validated filenames
within 1024 bytes each. Detail keys are path, stage, expected and actual_type.
Level defaults to error and also accepts warning and info.

The projection replaces controls and redacts common credential patterns
and URLs. Never put error strings, secrets, process output or unvalidated
module data into public fields.
