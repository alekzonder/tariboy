import {
  anonymous,
  compatible,
  session,
  createConnection,
  ConnectionError,
  HttpError,
  type RpcClient,
  type Connection,
} from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";
import { createHttpClient } from "@tariboy/http-client";
import type {
  ConnectionState,
  Server,
  ThreadAttachments,
} from "@tariboy/ui-sdk";
import { createStore } from "zustand/vanilla";

type Credentials = Parameters<Connection["login"]>[0];
export type Fixture = {
  client: (id: string) => RpcClient;
  threadAttachments?: (id: string) => ThreadAttachments | undefined;
  apis?: (id: string) => Record<string, string>;
};
type Monitor = { stop?: () => Promise<void> };
type Profile = {
  server: Server;
  retry?: ReturnType<typeof setTimeout>;
  delay?: number;
  id: string;
  rpc: RpcClient;
  transport?: Connection;
  identity?: string;
  attachments?: ThreadAttachments;
  scope?: string[];
  cleanupScope?: string[];
  discovery: number;
  monitor?: Monitor;
  verification?: Promise<boolean>;
  recovering?: string;
};
export const unavailable: RpcClient = {
  async call() {
    throw new ConnectionError("Server unavailable");
  },
  async watch() {
    throw new ConnectionError("Server unavailable");
  },
  async stream() {
    throw new ConnectionError("Server unavailable");
  },
  async watchThread() {
    throw new ConnectionError("Server unavailable");
  },
};
export function createConnections(
  clear: (serverId: string, prefix?: string[]) => Promise<void>,
  persistent: boolean,
  fixture?: Fixture,
) {
  const profiles = new Map<string, Profile>();
  const states = createStore<Record<string, ConnectionState>>(() => ({}));
  function set(id: string, state: ConnectionState) {
    states.setState({ [id]: state });
  }
  async function disconnect(
    id: string,
    reason: "logout" | "forget" | "revoked" | "close" = "logout",
    forgottenAddress?: string,
  ) {
    const current = profiles.get(id);
    clearTimeout(current?.retry);
    profiles.delete(id);
    let prefix = current?.cleanupScope;
    if (reason === "close") prefix = undefined;
    if (reason === "forget")
      prefix = forgottenAddress
        ? [location.origin, id, forgottenAddress]
        : undefined;
    const cleared = clear(id, prefix);
    set(id, { status: "signed-out", apis: {} });
    const c = current?.transport;
    if (!c) return cleared;
    try {
      if (reason === "logout" || reason === "forget") await c.logout();
    } catch {
      if (!profiles.has(id))
        set(id, {
          status: "signed-out",
          apis: {},
          error: new Error(
            "Signed out here. Server logout could not be confirmed.",
          ),
        });
    } finally {
      c.close();
      await cleared;
    }
  }
  function fail(id: string, profile: Profile, error: unknown) {
    if (profiles.get(id) !== profile) return;
    profile.discovery++;
    if (error instanceof HttpError && [401, 403].includes(error.status)) {
      void disconnect(id, "revoked");
      return;
    }
    const previous = states.getState()[id];
    const apis = previous?.profileId === profile.id ? previous.apis : {};
    set(id, {
      status: "offline",
      apis,
      profileId: profile.id,
      error: new Error(
        Object.keys(apis).length
          ? "Reconnecting…"
          : "Connection failed. Check the address, allowed origin and client certificate.",
      ),
    });
    if (!profile.retry) {
      profile.delay = Math.min((profile.delay ?? 500) * 2, 30000);
      profile.retry = setTimeout(() => {
        if (profiles.get(id) === profile) void reconnect(profile.server);
      }, profile.delay);
    }
  }
  function acceptIdentity(
    id: string,
    profile: Profile,
    request: number,
    owner?: Awaited<ReturnType<typeof identify>>,
  ) {
    const scope = owner?.scope;
    if (profiles.get(id) !== profile || request !== profile.discovery)
      return false;
    const identity = JSON.stringify(scope);
    if (!scope || profile.identity !== identity) {
      if (profile.identity || states.getState()[id]?.profileId) {
        void clear(id);
        profile.id = crypto.randomUUID();
        profile.rpc = bind(id, profile, profile.transport!);
        delete profile.monitor;
        set(id, { status: "connecting", apis: {}, profileId: profile.id });
      }
      profile.identity = identity;
      profile.attachments = owner
        ? bindAttachments(id, profile, owner.identity)
        : undefined;
      if (persistent) {
        profile.scope = scope;
        if (scope) profile.cleanupScope = scope;
      }
    }
    return true;
  }
  function bindAttachments(
    id: string,
    profile: Profile,
    identity: { installation_id: string; principal_id: string },
  ): ThreadAttachments {
    const token = profile.id;
    const client = createHttpClient(profile.transport!);
    function ensureCurrent(completed = false) {
      const current = states.getState()[id];
      if (
        current?.profileId !== token ||
        (!completed && current.status !== "connected") ||
        !compatible(current.apis.core, "1.9.0")
      )
        throw new ConnectionError("Server unavailable");
    }
    async function request<T>(send: () => Promise<T>) {
      ensureCurrent();
      try {
        const result = await send();
        ensureCurrent(true);
        return result;
      } catch (error) {
        if (
          profile.id === token &&
          error instanceof HttpError &&
          [401, 403].includes(error.status)
        )
          fail(id, profile, error);
        throw error;
      }
    }
    return {
      upload: (thread_id, cwd, files, signal) =>
        request(() =>
          client.uploadThreadAttachments(
            {
              ...identity,
              thread_id,
              cwd,
              files: files.map(({ name, size }) => ({ name, size })),
            },
            files,
            signal,
          ),
        ),
      info: (thread_id, batch_ids) =>
        request(() => client.threadAttachmentsInfo({ thread_id, batch_ids })),
    };
  }
  async function discover(id: string, profile: Profile, server?: Server) {
    const c = profile.transport!;
    const request = ++profile.discovery;
    try {
      const catalog = await c.refresh();
      if (profiles.get(id) !== profile || request !== profile.discovery) return;
      const apis = catalog["x-tariboy-apis"];
      if (
        !apis ||
        typeof apis !== "object" ||
        Array.isArray(apis) ||
        !Object.values(apis).every((v) => typeof v === "string")
      )
        throw new Error("Invalid API catalog");
      if (server) {
        const scope = await identify(c, server);
        if (!acceptIdentity(id, profile, request, scope)) return;
      }
      set(id, {
        status: "connected",
        profileId: profile.id,
        apis: apis as Record<string, string>,
      });
    } catch (error) {
      if (request === profile.discovery) fail(id, profile, error);
    }
  }
  function bind(id: string, profile: Profile, client: RpcClient): RpcClient {
    const token = profile.id;
    const active = () => profiles.get(id) === profile && profile.id === token;
    function ensureCurrent(method?: string) {
      // A thread gap may require both reads before the stream ACK. Keep writes
      // and new subscriptions disabled until the connection is ready.
      const recoveryRead =
        profile.recovering === token &&
        (method === "core.thread.get" ||
          method === "core.thread.history" ||
          method === "core.thread.history-page");
      if (
        !active() ||
        (!recoveryRead && states.getState()[id]?.status !== "connected")
      )
        throw new ConnectionError("Server unavailable");
    }
    function onError(error: unknown) {
      if (
        active() &&
        error instanceof HttpError &&
        [401, 403].includes(error.status)
      )
        fail(id, profile, error);
    }
    function current<T>(receive: (value: T) => void) {
      return (value: T) => {
        if (
          active() &&
          (profile.recovering === token ||
            states.getState()[id]?.status === "connected")
        )
          return receive(value);
      };
    }
    // Both queued old batches and early restored batches await the identity
    // decision. The SDK needs queued callbacks to finish before it can restore.
    function verified<T>(receive: (value: T) => void) {
      const deliver = current(receive);
      return (value: T) =>
        profile.verification
          ? profile.verification.then((ok) => {
              if (ok && active()) return receive(value);
            })
          : deliver(value);
    }
    return {
      async call(...args) {
        ensureCurrent(args[0]);
        try {
          const value = await client.call(...args);
          ensureCurrent(args[0]);
          return value;
        } catch (error) {
          onError(error);
          throw error;
        }
      },
      async watch(method, params, next, error, ...rest) {
        ensureCurrent();
        return client
          .watch(method, params, current(next), current(error), ...rest)
          .catch((error) => {
            onError(error);
            throw error;
          });
      },
      async stream(method, params, cursor, next, end, version, decode) {
        ensureCurrent();
        return client
          .stream(
            method,
            params,
            cursor,
            verified(next),
            verified(end),
            version,
            decode,
          )
          .catch((error) => {
            onError(error);
            throw error;
          });
      },
      async watchThread(params, next, error, ...rest) {
        ensureCurrent();
        return client
          .watchThread(params, verified(next), verified(error), ...rest)
          .catch((error) => {
            onError(error);
            throw error;
          });
      },
    };
  }
  async function start(server: Server, credentials?: Credentials) {
    const { id } = server;
    if (profiles.has(id)) return;
    if (server.mode === "secure" && !fixture) {
      if (location.protocol !== "https:") {
        set(id, {
          status: "signed-out",
          apis: {},
          error: new Error(
            "Open the UI Host over HTTPS, then add this server and sign in with your client certificate.",
          ),
        });
        return;
      }
      if (!credentials) {
        set(id, { status: "signed-out", apis: {} });
        return;
      }
    }
    const transport = fixture
      ? undefined
      : createConnection({
          baseUrl: server.url,
          telemetry: async (...args) =>
            (await import("./telemetry")).createTelemetry(...args),
          auth: server.mode === "local" ? anonymous() : session(),
        });
    const client = fixture?.client(id) ?? transport!;
    const profile: Profile = {
      server,
      id: crypto.randomUUID(),
      transport,
      discovery: 0,
      rpc: unavailable,
    };
    profile.rpc = bind(id, profile, client);
    profiles.set(id, profile);
    if (!transport) return connectFixture(id, profile);
    set(id, { status: "connecting", apis: {} });
    if (credentials) {
      try {
        await transport.login(credentials);
      } catch {
        if (profiles.get(id) === profile) {
          profiles.delete(id);
          transport.close();
          set(id, {
            status: "signed-out",
            apis: {},
            error: new Error(
              "Sign-in failed. Check your credentials, HTTPS origin and client certificate.",
            ),
          });
        }
        return;
      }
    }
    if (profiles.get(id) === profile) await monitor(server, profile);
  }
  async function monitor(server: Server, profile: Profile, verified = false) {
    const { id } = server;
    await discover(id, profile, verified ? undefined : server);
    if (
      profiles.get(id) !== profile ||
      profile.monitor ||
      states.getState()[id]?.status !== "connected"
    )
      return;
    const current: Monitor = {};
    profile.monitor = current;
    function failed(error: unknown) {
      if (profile.monitor !== current) return;
      delete profile.monitor;
      // The SDK retains watches on socket loss but removes them on terminal errors.
      void current.stop?.().catch(() => {});
      // Replacing an open socket also closes its old monitor. The current attempt owns retry.
      if (
        profile.verification &&
        states.getState()[id]?.status === "connecting"
      )
        return;
      fail(id, profile, error);
    }
    try {
      current.stop = await createCoreClient(
        profile.transport!,
      ).core.module.list.watch(
        {},
        () => {
          if (
            profiles.get(id) === profile &&
            profile.monitor === current &&
            states.getState()[id]?.status === "connected"
          )
            void discover(id, profile);
        },
        failed,
      );
      if (profile.monitor !== current) await current.stop();
      else profile.delay = undefined;
    } catch (error) {
      failed(error);
    }
  }
  function connectFixture(id: string, profile: Profile) {
    set(id, {
      status: "connected",
      profileId: profile.id,
      apis: fixture?.apis?.(id) ?? {
        core: fixture?.threadAttachments ? "1.9.0" : version,
      },
    });
  }
  async function reconnect(server: Server) {
    const { id } = server;
    const profile = profiles.get(id);
    if (!profile) return start(server);
    if (!profile.transport) return connectFixture(id, profile);
    if (profile.verification || states.getState()[id]?.status === "connecting")
      return;
    const verified = Promise.withResolvers<boolean>();
    profile.verification = verified.promise;
    const previous = profile.id;
    const request = ++profile.discovery;
    clearTimeout(profile.retry);
    profile.retry = undefined;
    const before = states.getState()[id];
    set(id, {
      status: "connecting",
      apis: before.status === "offline" ? before.apis : {},
      profileId: profile.id,
    });
    try {
      // Verify over HTTP before the SDK can resend subscription filters or cursors.
      const scope = await identify(profile.transport, server);
      if (!acceptIdentity(id, profile, request, scope)) return;
      const restore = previous === profile.id;
      if (restore) profile.recovering = previous;
      verified.resolve(true);
      await profile.transport.reconnect({ restore });
      if (profiles.get(id) === profile) await monitor(server, profile, true);
    } catch (error) {
      fail(id, profile, error);
    } finally {
      if (profile.verification === verified.promise) {
        delete profile.recovering;
        delete profile.verification;
      }
      verified.resolve(false);
    }
  }
  return {
    states,
    start,
    disconnect,
    reconnect,
    localProfile: (id: string) => profiles.get(id),
    profile: (id: string) =>
      states.getState()[id]?.status === "connected"
        ? profiles.get(id)
        : undefined,
    rpc: (id: string) => profiles.get(id)?.rpc ?? unavailable,
    threadAttachments: (id: string) =>
      fixture ? fixture.threadAttachments?.(id) : profiles.get(id)?.attachments,
    close() {
      for (const id of profiles.keys()) void disconnect(id, "close");
    },
  };
}

export function transient(error: unknown) {
  return (
    error instanceof ConnectionError ||
    (error instanceof DOMException &&
      ["TimeoutError", "AbortError"].includes(error.name)) ||
    (error instanceof HttpError &&
      (error.status >= 500 || [408, 429].includes(error.status)))
  );
}

async function identify(client: RpcClient, server: Server) {
  try {
    const { installation_id, principal_id } = await createCoreClient(
      client,
    ).daemon.identity({});
    if (
      typeof installation_id === "string" &&
      installation_id.trim() &&
      typeof principal_id === "string" &&
      principal_id.trim()
    )
      return {
        scope: [
          location.origin,
          server.id,
          server.url,
          installation_id,
          principal_id,
        ],
        identity: { installation_id, principal_id },
      };
  } catch (error) {
    if (
      transient(error) ||
      (error instanceof HttpError && [401, 403].includes(error.status))
    )
      throw error;
    // Without a verified owner, a fresh in-memory profile can still use the server.
  }
}
