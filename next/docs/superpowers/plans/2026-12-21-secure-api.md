# Secure operator API Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Support local operators, authenticated remote teams and a loopback root operator in Next.

**Architecture:** Keep operator policy in tariboyd. Share authkit types across the transport and CLI. Keep core independent.

**Tech Stack:** Go 1.26.3, modernc SQLite, crypto/tls, x509, Argon2id, JSON-RPC.

**Spec:** [Approved design](../specs/2026-12-21-secure-api-design.md)

## Global Constraints

Only next/. Isolate HOME, TARIBOY_BASE_DIR and TARIBOY_RUNTIME_DIR. Never use live state or port 9990 in tests. No automatic replay. Directories 0700, secrets 0600. No secrets in diagnostics. Each test step begins red, runs again after implementation and must pass before committing that task by path.

## Review Focus

- A preexisting base or legacy token file must never silently become anonymous.
- A valid TLS chain cannot substitute for a registered, active certificate.
- A lost bearer or certificate revokes access on open streams too.
- Context selection must not send another profile's secrets.
- Expired TLS material must not strand root.

## Shared contracts

Paths relative to next/. Module libs/authkit exposes Options{ServerNames, ServerCert, ServerKey, ClientCA string, Idle, Absolute, CALife, ServerLife, ClientLife time.Duration}. ServerNames is comma separated. config.Config adds Mode, AdminListen string, AuthRecovery bool, Auth authkit.Options. config.LockBase(base string) (*os.File,error) locks core.db.lock after format check. config.AdminClient(c Config) (*http.Client,error) verifies the local server using config.AdminProof(key []byte) http.Handler on /proof and config.NewProof(c Config) ([]byte,error) writes a random private runtime key. config.RootToken(c Config) (string,error), config.SaveRoot(c Config, token string) error.

authkit.Init(base string,o Options) (string,error), Reset(base string) (string,error), Open(base string,o Options) (*Store,error), Close() error. Store.TLS() (*tls.Config,error), Root(token string) bool, Login(cert *x509.Certificate,user,password string) (string,error), Check(cert *x509.Certificate,token string,touch bool) (Principal,error), Do(p Principal,r Request) (any,error). Principal{ID,User string,Root bool}. Request{Action,User,Password,Current,Name,ID,PEM,TTL string} JSON lower case. Login POST /login with Request returning {"token":"..."}. Auth management uses POST /auth with Request, returning raw JSON value. Actions user.create/list/delete/reset-password, password.change, cert.issue/sign/import/list/revoke, ca.rotate, server.renew, token.create/list/revoke, session.list/revoke, logout. TTL empty defaults to 90 days, never or duration. Credential results use JSON token, cert, key, ca as appropriate. cert/ca/key PEM. Revoke by ID. Authkit owns authorization of actions. No password or secret through RPC metadata.

### Task 1. Authentication library

- [ ] In libs/authkit/store_test.go exercise TestAccess with two users and two leaves, assert Check(aliceCert,bobToken,false) fails, second Alice leaf still works after first revoked, fake clock expiry at 7d idle or 30d absolute, 90d default and never. Cover wrong passwords, reset, owner checks, logout, root-only actions, deletion and reuse, CSR, external chains, expired CA.
- [ ] Run GOWORK=off go test ./... inside libs/authkit and confirm missing implementation.
- [ ] Create libs/authkit/{store,cert,actions}.go and go.mod implementing the shared contracts with private SQLite, clock injection, bounded password verification and manual issuance.
- [ ] Repeat tests including -race, inspect diff and commit library.

### Task 2. Configuration and lifecycle

- [ ] Test mode validation, anonymous external bind denial, legacy hash compatibility, exclusive lock, symlink rejection, impostor port and incompatible rollback under internal/config and internal/cli/local.
- [ ] Run go test ./internal/config ./internal/cli/local and observe missing mode support.
- [ ] Implement shared config in internal/config/{config,auth,admin}.go. Update go.work, go.mod, internal/cli/local/{daemon,update}.go and installation gates. Probe secure using authenticated HTTP. Scrub child environment.
- [ ] Repeat package tests, commit after passing.

### Task 3. Daemon transport

- [ ] Add internal/daemon/transport tests for origins, wrong owners, denied admin and revoked sockets. Exercise recovery without runtime.
- [ ] Run go test ./internal/daemon/... and verify red.
- [ ] Update internal/daemon/server.go, transport/server.go and daemon entry point. Serve listeners from shared contracts. Enforce mTLS and principal on every public channel. Recheck watches and idle streams. Restrict recovery to root maintenance. Keep Unix and legacy separate.
- [ ] Repeat daemon tests including race, inspect diff and commit.

### Task 4. CLI

- [ ] Add internal/cli tests for context precedence, missing contexts, crossed secrets, private files and redaction. Run go test ./internal/cli/... for red.
- [ ] Implement command routing, contexts, login, auth actions, offline init/reset, CSR and files in internal/cli and remote/client.go. Reuse shared clients for discovery, watch and terminal. Preserve JSON and offline help.
- [ ] Run tests again and regenerate catalog with go generate ./internal/cli/remote. Inspect diff and commit.

### Task 5. Integration and release

- [ ] Exercise isolated binaries in scripts/secure-api-test.sh. Check root creates users, public login, actual RPC, unauthorized cases, revocation and stop. Record failures before fixes.
- [ ] Update docs/docs/binaries/operator-cli.mdx and architecture/state-model.mdx with commands, recovery, upgrade and trust boundaries. Resolve integration findings and add checks to Makefile.
- [ ] Run make check, make full-check, review the complete diff, commit and push. Rebase merge only after all PR checks pass.
- [ ] Cut the next minor with scripts/set-version.sh on merged main. Verify published dependencies, CI and release artifacts. Deploy with tariboy update after status and operations preflight. Compare installed binaries and confirm daemon version without changing access mode.
