# Keep session adapter rules in harnesskit

Preserve session bindings, history access and diagnostic redaction. Keep the
wire format and stored records unchanged.

1. Test and implement three pure decisions in harnesskit. A Codex session
   can follow a directory change and can probe history when support is
   unknown. Only a recognized model error can carry a safe message.
   Run the standalone harnesskit tests and merge the library first.
2. Pin the published harnesskit commit in next and core. Delegate the
   decisions from core while retaining its checks for binding identity,
   session presence and failed iterations. Guard the production boundary
   while allowing adapter fixtures in tests.
3. Run the boundary tests, standalone core tests, make check and the external
   consumer with published dependencies. Merge after CI passes.
