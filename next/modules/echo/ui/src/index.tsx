import type { RpcClient } from "@tariboy/client";
import { Button, ValidationMessage } from "@tariboy/design-system";
import { createEchoClient, version } from "@tariboy/echo-client";
import {
  defineModule,
  Link,
  serverName,
  useApiAvailable,
  useMutation,
  useServers,
} from "@tariboy/ui-sdk";
import "./styles.css";

const ping = {
  method: "echo.messages.ping",
  version,
  bind: (client: RpcClient) => createEchoClient(client).messages.ping,
};

function Target({ serverId, name }: { serverId: string; name: string }) {
  const available = useApiAvailable({ serverId, api: "echo", version });
  const { mutate, isPending, data, error } = useMutation(ping, { serverId });
  if (!available) return <p>Echo unavailable on {name}</p>;
  return (
    <div>
      <Button
        variant="outlined"
        disabled={isPending}
        onClick={() => void mutate({}).catch(() => {})}
      >
        Ping {name}
      </Button>
      <span role="status">
        {isPending ? "Waiting…" : data && name + " replied " + data}
      </span>
      {error && (
        <ValidationMessage>Could not reach Echo on {name}.</ValidationMessage>
      )}
    </div>
  );
}

function Echo() {
  const servers = useServers();
  return (
    <section className="echo-targets">
      <h1>Echo</h1>
      {servers.map(({ id }) => (
        <Target key={id} serverId={id} name={serverName(servers, id)} />
      ))}
    </section>
  );
}

export default defineModule({
  id: "echo",
  activate({ screens, slots }) {
    screens.register({
      id: "servers",
      title: "Echo",
      path: "servers",
      scope: "workspace",
      component: Echo,
    });
    slots.register("sidebar.sections", {
      id: "link",
      title: "Echo",
      component: () => (
        <Link className="item" screen="echo.servers">
          Echo
        </Link>
      ),
    });
  },
});
