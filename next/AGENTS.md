# Autonomous runtime

Work from this directory. Read README.md, docs/docs/development.mdx and the relevant
architecture pages here. Keep new runtime development inside this tree. Do not
import or link to code outside it in this repository. Promotion to the root
requires an explicit user decision.

Use the local go.work for development and keep each go.mod independently
buildable with GOWORK=off. Run make check at integration boundaries. Use
make full-check when changing distribution behavior. For RPC changes run
go generate ./internal/cli/remote and verify the checked-in catalog.
The root HTTP registry, UI and release tooling apply only to the older tree.

Keep the root safety rules. Use temporary HOME, TARIBOY_BASE_DIR and
TARIBOY_RUNTIME_DIR values for tests. Never use live state or listeners.

Use prepared goqu datasets for database queries. Keep schema changes in
numbered, embedded goose migrations under the owning package's migrations/sqlite/.
Never edit a released migration. Add an upgrade test with existing data.
See the SQLite section in docs/docs/development.mdx.
