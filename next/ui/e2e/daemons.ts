import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import {
  copyFileSync,
  globSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:net";
import { resolve } from "node:path";
import { backup, DatabaseSync } from "node:sqlite";
import { setTimeout as delay } from "node:timers/promises";
import { anonymous, createConnection, RpcError } from "@tariboy/client";
import {
  createCoreClient,
  type CoreThreadGetParams,
  type CoreThreadGetResult,
} from "@tariboy/core-client";

export async function freeAddress() {
  const server = createServer().listen(0, "127.0.0.1");
  await once(server, "listening");
  const address = server.address();
  await new Promise<void>((finish) => server.close(() => finish()));
  assert(address && typeof address !== "string" && address.port !== 9990);
  return "127.0.0.1:" + address.port;
}

export async function daemon(
  origin: string,
  seed?: string,
  harness: "opencode" | "codex" = "opencode",
  tracing = false,
) {
  const address = await freeAddress();
  const url = "http://" + address;
  const connection = createConnection({ baseUrl: url, auth: anonymous() });
  const { core, daemon } = createCoreClient(connection);
  const home = mkdtempSync("/tmp/tb-web-");
  const base = home + "/data";
  const cwd = home + "/studio";
  const runtime = home + "/run";
  let child: ReturnType<typeof spawn> | undefined;
  async function close() {
    connection.close();
    if (
      child?.pid &&
      child.exitCode === null &&
      child.signalCode === null &&
      child.kill()
    )
      await once(child, "exit");
    rmSync(home, { recursive: true });
  }
  try {
    if (seed) {
      // Snapshot only the fresh registration. Never clone the installation identity or a live run.
      mkdirSync(base, { mode: 0o700 });
      const db = new DatabaseSync(seed + "/core.db", { readOnly: true });
      try {
        await backup(db, base + "/core.db");
        copyFileSync(seed + "/VERSION", base + "/VERSION");
      } finally {
        db.close();
      }
    }
    mkdirSync(cwd);
    symlinkSync(
      resolve("core/internal/testdata", harness),
      home + "/" + harness,
    );
    const bin = process.env.TARIBOY_BROWSER_BIN ?? resolve("bin");
    const env: NodeJS.ProcessEnv = {
      NODE_ENV: "test",
      HOME: home,
      PATH: home + ":/usr/bin:/bin",
      TARIBOY_BASE_DIR: base,
      TARIBOY_RUNTIME_DIR: runtime,
      TARIBOY_SHELL_ENV: "1",
      TARIBOY_SETTINGS_OPERATORS: "local",
    };
    if (tracing) {
      env.TARIBOY_CONFIG = home + "/config.yaml";
      writeFileSync(env.TARIBOY_CONFIG, "tracing:\n  enabled: true\n", {
        mode: 0o600,
      });
    }
    child = spawn(
      bin + "/tariboyd",
      [
        "--listen",
        address,
        "--access-mode",
        "local",
        "--allowed-origins",
        origin,
      ],
      {
        cwd: home,
        stdio: "inherit",
        env,
      },
    );
    await once(child, "spawn");
    for (let i = 0; i < 250; i++) {
      assert.equal(child.exitCode, null, "Test daemon exited");
      const [file] = globSync(runtime + "/*/daemon.json");
      if (file) {
        assert.equal(JSON.parse(readFileSync(file, "utf8")).pid, child.pid);
        assert.equal((await daemon.status({})).pid, child.pid);
        return {
          url,
          cwd,
          base,
          identity: daemon.identity,
          thread: core.thread,
          image: core.image,
          iteration: core.iteration,
          module(...args: string[]) {
            execFileSync(bin + "/tariboy", ["--json", "module", ...args], {
              cwd: home,
              env,
              timeout: 30_000,
            });
          },
          async stop() {
            try {
              if (
                child?.exitCode === null &&
                child.signalCode === null &&
                (await daemon.status({})).pid === child.pid
              ) {
                for (const { name } of (await core.agent.list({})) ?? []) {
                  await core.agent.stop({ name });
                  const deadline = Date.now() + 5000;
                  while (
                    (await core.iteration.list({ name }))?.[0]?.status ===
                    "running"
                  ) {
                    assert(Date.now() < deadline, "Test agent did not stop");
                    await delay(20);
                  }
                }
                for (const { id, agent } of (await core.thread.list({})) ?? [])
                  if (!agent) await removeTestThread(core.thread, id);
              }
            } finally {
              await close();
            }
          },
        };
      }
      await delay(20);
    }
    throw new Error("Test daemon did not publish its identity");
  } catch (error) {
    await close();
    throw error;
  }
}

export async function removeTestThread(
  thread: Pick<
    ReturnType<typeof createCoreClient>["core"]["thread"],
    "cancel" | "remove"
  > & { get(params: CoreThreadGetParams): Promise<CoreThreadGetResult> },
  id: string,
) {
  let cancelled: string | undefined;
  const deadline = Date.now() + 5000;
  for (;;) {
    assert(Date.now() < deadline, "Test thread did not become idle");
    try {
      const { run_id, request_id, status } = await thread.get({ id });
      if (!request_id && status !== "starting" && status !== "uncertain") {
        await thread.remove({ id });
        return;
      }
      if (
        run_id &&
        request_id &&
        status !== "cancelling" &&
        cancelled !== request_id
      ) {
        await thread.cancel({ id, run_id, request_id });
        cancelled = request_id;
      }
    } catch (error) {
      if (!(error instanceof RpcError) || error.code !== -32000) throw error;
      const data = error.data;
      const diagnostic =
        data && typeof data === "object" && "error" in data
          ? data.error
          : undefined;
      if (
        !diagnostic ||
        typeof diagnostic !== "object" ||
        !("code" in diagnostic) ||
        diagnostic.code !== "thread.busy"
      )
        throw error;
    }
    await delay(20);
  }
}
