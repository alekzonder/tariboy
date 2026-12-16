import { spawn, spawnSync } from "node:child_process";
import { chmodSync, lstatSync, mkdirSync, mkdtempSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const uiDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const repoDir = path.resolve(uiDir, "..");
const testRoot = mkdtempSync(path.join(tmpdir(), "tariboy-tasks-e2e-"));
const baseDir = path.join(testRoot, "base");
const runtimeDir = path.join(testRoot, "runtime");
const daemonBin = path.join(testRoot, process.platform === "win32" ? "tariboyd.exe" : "tariboyd");
mkdirSync(baseDir);
mkdirSync(runtimeDir);

const commands = [
  "./cmd/tariboyd",
  "./cmd/tariboy-tasks",
  "./cmd/tariboy-module-tasks",
  "./cmd/tariboy-module-assessments",
  "./cmd/tariboy-module-stores",
  "./cmd/tariboy-module-compose",
  "./cmd/tariboy-module-scheduler",
  "./cmd/tariboy-module-groups",
];
const build = spawnSync("go", ["build", "-trimpath", "-o", testRoot, ...commands], {
  cwd: repoDir,
  stdio: "inherit",
});
if (build.status !== 0) {
  rmSync(testRoot, { recursive: true, force: true });
  throw new Error(`failed to build Tasks E2E daemon from the working tree (exit ${build.status})`);
}

// make ui-dev passes a free port; the Playwright suites use the default.
const apiAddr = `127.0.0.1:${process.env.TARIBOY_UI_DEV_API_PORT || 4176}`;
const baseURL = `http://${apiAddr}`;
let closing = false;
let forceTimer;
let resolveDaemonExit;
const daemonExit = new Promise((resolve) => {
  resolveDaemonExit = resolve;
});
const daemonEnv = {
  HOME: testRoot,
  LANG: "C.UTF-8",
  LOGNAME: "tasks-e2e",
  PATH: "/usr/local/bin:/usr/bin:/bin",
  SHELL: "/bin/sh",
  TMPDIR: testRoot,
  USER: "tasks-e2e",
  TARIBOY_BASE_DIR: baseDir,
  TARIBOY_RUNTIME_DIR: runtimeDir,
  TARIBOY_ONBOARDING: "off",
};

const daemon = spawn(daemonBin, ["--http-addr", apiAddr, "--log-level", "error"], {
  cwd: repoDir,
  env: daemonEnv,
  stdio: "inherit",
});

// A built workflow image is stored read-only; rmSync cannot delete it until the
// owner may write again.
function makeWritable(dir) {
  chmodSync(dir, 0o700);
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const entryPath = path.join(dir, entry.name);
    if (entry.isDirectory()) makeWritable(entryPath);
    else if (!lstatSync(entryPath).isSymbolicLink()) chmodSync(entryPath, 0o600);
  }
}

function removeState() {
  try {
    makeWritable(testRoot);
  } catch (error) {
    // Nothing to unlock when the state is already gone; anything else is real.
    if (error?.code !== "ENOENT") throw error;
  }
  rmSync(testRoot, { recursive: true, force: true });
}

function shutdown() {
  if (closing) return;
  closing = true;
  daemon.kill("SIGTERM");
  forceTimer = setTimeout(() => daemon.kill("SIGKILL"), 5_000);
}

process.on("SIGINT", shutdown);
process.on("SIGTERM", shutdown);
daemon.on("exit", (code, signal) => {
  if (forceTimer) clearTimeout(forceTimer);
  removeState();
  if (!closing) {
    process.exitCode = code ?? (signal ? 1 : 0);
  }
  resolveDaemonExit();
});

async function read(path, signal) {
  try {
    const response = await fetch(baseURL + path, { signal });
    if (response.ok) return await response.json();
  } catch {
    // The listener may not have started yet.
  }
}

const deadline = AbortSignal.timeout(10_000);
while (!deadline.aborted) {
  if (daemon.exitCode !== null || daemon.signalCode !== null) {
    throw new Error("isolated Tasks E2E daemon exited before becoming ready");
  }
  const status = await read("/api/daemon/status", deadline);
  if (status) {
    if (status.result?.base_dir !== baseDir) {
      shutdown();
      await daemonExit;
      throw new Error(`refusing daemon at ${baseURL}: it does not own the isolated test state`);
    }
    if (
      (await read("/api/tasks?limit=1", deadline))?.ok &&
      (await read("/api/stores", deadline))?.ok
    )
      break;
  }
  await new Promise((resolve) => setTimeout(resolve, 100));
}

if (deadline.aborted) {
  shutdown();
  await daemonExit;
  throw new Error(`isolated Tasks E2E daemon did not serve Tasks and Stores at ${baseURL}`);
}
console.log(`isolated Tasks E2E daemon ready at ${baseURL}`);
await daemonExit;
