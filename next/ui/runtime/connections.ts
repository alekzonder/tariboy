import {
  anonymous,
  session,
  createConnection,
  ConnectionError,
  HttpError,
  type RpcClient,
  type Connection,
} from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";
import type { ConnectionState, Server } from "@tariboy/ui-sdk";
import { createStore } from "zustand/vanilla";

type Credentials = Parameters<Connection["login"]>[0];
export type Fixture = {
  client: (id: string) => RpcClient;
  apis?: (id: string) => Record<string, string>;
};
type Profile = {
  id: string;
  rpc: RpcClient;
  transport?: Connection;
  discovery: number;
  watching: boolean;
};
export const unavailable: RpcClient = {
  async call() {
    throw new ConnectionError("Server unavailable");
  },
  async watch() {
    throw new ConnectionError("Server unavailable");
  },
  async watchThread() {
    throw new ConnectionError("Server unavailable");
  },
};
export function createConnections(
  clear: (serverId: string) => void,
  fixture?: Fixture,
) {
  const profiles = new Map<string, Profile>();
  const states = createStore<Record<string, ConnectionState>>(() => ({}));
  function set(id: string, state: ConnectionState) {
    states.setState({ [id]: state });
  }
  async function disconnect(id: string, logout = true) {
    const current = profiles.get(id);
    profiles.delete(id);
    clear(id);
    set(id, { status: "signed-out", apis: {} });
    const c = current?.transport;
    if (!c) return;
    try {
      if (logout) await c.logout();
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
    }
  }
  function fail(id: string, profile: Profile, error: unknown) {
    if (profiles.get(id) !== profile) return;
    profile.discovery++;
    if (error instanceof HttpError && [401, 403].includes(error.status)) {
      void disconnect(id, false);
      return;
    }
    set(id, {
      status: "offline",
      apis: {},
      profileId: profile.id,
      error: new Error(
        "Connection failed. Check the address, allowed origin and client certificate.",
      ),
    });
  }
  async function discover(id: string, profile: Profile) {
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
      set(id, {
        status: "connected",
        profileId: profile.id,
        apis: apis as Record<string, string>,
      });
    } catch (error) {
      if (request === profile.discovery) fail(id, profile, error);
    }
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
          auth: server.mode === "local" ? anonymous() : session(),
        });
    const client = fixture?.client(id) ?? transport!;
    function ensureCurrent() {
      if (
        profiles.get(id) !== profile ||
        states.getState()[id]?.status !== "connected"
      )
        throw new ConnectionError("Server unavailable");
    }
    function onError(error: unknown) {
      if (error instanceof HttpError && [401, 403].includes(error.status))
        fail(id, profile, error);
    }
    function current<T>(receive: (value: T) => void) {
      return (value: T) => {
        if (profiles.get(id) === profile) receive(value);
      };
    }
    const profile: Profile = {
      id: crypto.randomUUID(),
      transport,
      discovery: 0,
      watching: false,
      rpc: {
        async call(...args) {
          ensureCurrent();
          try {
            const value = await client.call(...args);
            ensureCurrent();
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
        async watchThread(params, next, error, ...rest) {
          ensureCurrent();
          return client
            .watchThread(params, current(next), current(error), ...rest)
            .catch((error) => {
              onError(error);
              throw error;
            });
        },
      },
    };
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
    if (profiles.get(id) === profile) await monitor(id, profile);
  }
  async function monitor(id: string, profile: Profile) {
    await discover(id, profile);
    if (
      profiles.get(id) !== profile ||
      profile.watching ||
      states.getState()[id]?.status !== "connected"
    )
      return;
    try {
      await createCoreClient(profile.transport!).core.module.list.watch(
        {},
        () => void discover(id, profile),
        (error) => fail(id, profile, error),
      );
      profile.watching = true;
    } catch (error) {
      fail(id, profile, error);
    }
  }
  function connectFixture(id: string, profile: Profile) {
    set(id, {
      status: "connected",
      profileId: profile.id,
      apis: fixture?.apis?.(id) ?? { core: version },
    });
  }
  async function reconnect(server: Server) {
    const { id } = server;
    const profile = profiles.get(id);
    if (!profile) return start(server);
    if (!profile.transport) return connectFixture(id, profile);
    set(id, { status: "connecting", apis: {}, profileId: profile.id });
    try {
      await profile.transport.reconnect();
      if (profiles.get(id) === profile) await monitor(id, profile);
    } catch (error) {
      fail(id, profile, error);
    }
  }
  return {
    states,
    start,
    disconnect,
    reconnect,
    rpc: (id: string) => profiles.get(id)?.rpc ?? unavailable,
    close() {
      for (const id of profiles.keys()) void disconnect(id, false);
    },
  };
}
