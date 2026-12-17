# commandkit

Use one command description for discovery, help, completion and input validation.
The package uses only the Go standard library.

```go
type Build struct {
    Source string   `json:"source"`
    Name   string   `json:"name"`
    Tags   []string `json:"tags,omitempty"`
}
cmd, err := commandkit.Define[Build]("image.build",
    commandkit.Summary("Build an image"),
    commandkit.Description("Reads the directory when the operation starts."),
    commandkit.Arg("source").Required().Help("Image directory"),
    commandkit.Flag("name").Short("n").Required().Help("Image name"),
    commandkit.Flag("tags").Name("tag").Short("t").Help("Image tag"),
    commandkit.Background(),
    commandkit.Examples("tariboy image build . -n basic -t latest"),
    commandkit.Related("image.inspect"))
```

Check the error before publishing. Only declared JSON keys are accepted.
An untagged field uses its Go name. Underscores become hyphens in long
options by default. Use `Enum("one", "two")` for string choices and
`Default("one")` for optional defaults. Required means present, including
an explicit false. Requests can opt into `Watchable()`. Choose one of
`Local()`, `Background()` (operation) or `Stream()` to replace the request model.

Call `cmd.Parse(args)` after removing the command path and CLI controls
(help, verbosity, debug, JSON, detach and watch). Keep the separator and
all subsequent tokens intact. A positional argument also has a named form.
Positional values fill the next slot that has no value yet.
Supply values beginning with a dash with `--name=-value` or positionally
after `--`. Boolean switches take no value unless written as `--flag=false`.
Slices take repeated named values or one JSON array. One positional slot
consumes one token. Objects and raw JSON use JSON syntax.

On the server call `cmd.ValidateParams(raw)` with a single JSON object.
Both paths produce a map keyed by JSON field names with defaults applied.
Numbers retain their Go widths and named scalar types use their underlying
types. Nested JSON stays raw inside objects. Decode into the target RPC
struct and enforce nested constraints, application rules and permissions
before execution. The descriptor validates top-level field shapes only.

Use `cmd.HelpFor("tariboy")` to prefix usage and related commands with the
program name. `cmd.Help()` omits this prefix. Both keep examples verbatim.
Use `cmd.Completions()` for literal Bash candidates.
Never evaluate examples or metadata as shell code. At discovery, limit the
incoming message before strict JSON decoding, call `cmd.Validate()` (64 KiB
per encoded descriptor), enforce allowed models and reserved paths, and
publish only reviewed public text. Printable text can still contain secrets.
