import { useEffect, useRef, useState } from "react";
import {
  Pencil,
  Settings2,
  Trash2,
  Plus,
  Server as ServerIcon,
  LogIn,
  LogOut,
  RefreshCw,
} from "lucide-react";
import {
  Button,
  Spinner,
  Caption,
  Checkbox,
  ConfirmAction,
  Disclosure,
  Field,
  IconButton,
  Info,
  Select,
  Sheet,
  SidebarActions,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import type { Server } from "@tariboy/ui-sdk";
import { useWorkbench } from "../runtime/provider";

type Editor =
  | "new"
  | "rename"
  | "delete"
  | "add"
  | { action: "edit" | "forget" | "login"; server: Server };

export function Servers() {
  const { group, model, switchWorkspace } = useWorkbench();
  const { groups } = model.store.getState();
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return (
    <>
      <SidebarActions>
        <select
          aria-label="Workspace"
          value={group.id}
          onChange={(event) => switchWorkspace(event.target.value)}
        >
          {groups.map((g) => (
            <option key={g.id} value={g.id}>
              {g.name}
            </option>
          ))}
        </select>
        <IconButton
          ref={trigger}
          label="Workspace settings"
          icon={Settings2}
          onClick={() => setOpen(true)}
          aria-haspopup="dialog"
        />
      </SidebarActions>
      {open && (
        <Sheet
          title="Workspace settings"
          close={() => {
            setOpen(false);
            trigger.current?.focus();
          }}
        >
          <WorkspaceSettings />
        </Sheet>
      )}
    </>
  );
}

export function WorkspaceSettings({
  Access,
}: {
  Access?: React.ComponentType<{ initial: string }>;
}) {
  const { model, group, switchWorkspace } = useWorkbench();
  const { warning, servers, groups } = model.store.getState();
  const [editor, edit] = useState<Editor>();
  const [error, setError] = useState("");
  const back = useRef<HTMLElement | null>(null);
  const page = useRef<HTMLDivElement>(null);
  function show(next?: Editor) {
    if (next) back.current = document.activeElement as HTMLElement;
    setError("");
    edit(next);
  }
  useEffect(() => {
    if (!editor && back.current) {
      (back.current.isConnected
        ? back.current
        : page.current?.querySelector("button")
      )?.focus();
      back.current = null;
    }
  }, [editor]);
  if (editor) {
    const action = typeof editor === "string" ? editor : editor.action;
    const server = typeof editor === "string" ? undefined : editor.server;
    const workspace = action === "rename" || action === "new";
    const login = action === "login";
    const deleting = action === "delete" || action === "forget";
    const title = {
      new: "Create workspace",
      rename: "Rename workspace",
      delete: "Delete workspace",
      add: "Add server",
      edit: "Save server",
      forget: "Forget server",
      login: "Sign in",
    }[action];
    function save(form: FormData) {
      const read = (name: string) => String(form.get(name) ?? "");
      try {
        if (action === "new") switchWorkspace(model.addGroup(read("name")));
        else if (action === "rename") model.rename(group.id, read("name"));
        else if (login)
          void model.login(server!.id, {
            user: read("user").trim(),
            password: read("password"),
          });
        else
          model.saveServer(
            group.id,
            {
              name: read("name"),
              mode: read("mode") === "Secure" ? "secure" : "local",
              url: read("url"),
            },
            server?.id,
          );
        show();
      } catch (e) {
        setError((e as Error).message);
      }
    }
    return (
      <div className="fields">
        <SidebarActions>
          <strong>{title}</strong>
          <Button
            variant="outlined"
            onClick={() => show()}
            autoFocus={deleting}
          >
            Cancel
          </Button>
        </SidebarActions>
        {deleting ? (
          <ConfirmAction
            danger
            label="Confirm deletion"
            confirm={() => {
              if (server) model.forget(server.id);
              else switchWorkspace(model.removeGroup(group.id));
              show();
            }}
          >
            {server
              ? "Remove " +
                server.name +
                " (" +
                server.url +
                ") from all workspaces and discard its local drafts?"
              : "Delete " +
                group.name +
                " from this browser? Servers and their data will be kept."}
          </ConfirmAction>
        ) : (
          <form
            onSubmit={(event) => {
              event.preventDefault();
              save(new FormData(event.currentTarget));
            }}
          >
            {login ? (
              <>
                <p>Use your client certificate for {server!.url}.</p>
                <Field label="Username" stacked>
                  <TextInput
                    name="user"
                    required
                    autoFocus
                    autoComplete="username"
                  />
                </Field>
                <Field label="Password" stacked>
                  <input
                    name="password"
                    type="password"
                    required
                    autoComplete="current-password"
                  />
                </Field>
              </>
            ) : (
              <>
                <Field
                  stacked
                  label={workspace ? "Workspace name" : "Server name"}
                >
                  <TextInput
                    name="name"
                    autoFocus
                    required
                    defaultValue={
                      action === "rename" ? group.name : server?.name
                    }
                  />
                </Field>
                {!workspace && (
                  <>
                    {Access ? (
                      <Access
                        initial={server?.mode === "secure" ? "Secure" : "Local"}
                      />
                    ) : (
                      <Field stacked label="Access">
                        <Select
                          name="mode"
                          defaultValue={
                            server?.mode === "secure" ? "Secure" : "Local"
                          }
                          options={["Local", "Secure"]}
                        />
                      </Field>
                    )}
                    <Field stacked label="Server URL">
                      <TextInput
                        name="url"
                        required
                        placeholder="http://127.0.0.1:8081"
                        defaultValue={server?.url}
                      />
                    </Field>
                    <p>
                      Use HTTP on loopback for local access. Secure access
                      requires HTTPS and your client certificate.
                    </p>
                    {server && (
                      <p>
                        Changing access or address signs you out and clears
                        drafts on this server.
                      </p>
                    )}
                  </>
                )}
              </>
            )}
            {error && <ValidationMessage>{error}</ValidationMessage>}
            <Button type="submit" variant="action">
              {title}
            </Button>
          </form>
        )}
      </div>
    );
  }
  return (
    <div className="fields" ref={page}>
      {warning && <ValidationMessage>{warning}</ValidationMessage>}
      <SidebarActions>
        <strong>{group.name}</strong>
        <IconButton
          label="Rename workspace"
          icon={Pencil}
          onClick={() => show("rename")}
        />
        <IconButton
          label="Delete workspace"
          icon={Trash2}
          disabled={groups.length === 1}
          onClick={() => show("delete")}
        />
      </SidebarActions>
      <Button variant="outlined" onClick={() => show("new")}>
        <Plus aria-hidden />
        New workspace
      </Button>
      <Caption>Servers</Caption>
      {servers.length ? (
        <p>Select servers to include in this workspace.</p>
      ) : (
        <p>Add a server to start a conversation.</p>
      )}
      {servers.map((server) => {
        const { id, name, url, mode } = server;
        const state = model.connections.states.getState()[id];
        const status = state?.status ?? "connecting";
        const active = group.serverIds.includes(id);
        const secure = mode === "secure";
        const signedOut = status === "signed-out";
        return (
          <section key={id} aria-label={name + " " + url}>
            <Checkbox
              label={name}
              aria-label={"Include " + name}
              checked={active}
              onChange={(event) =>
                model.include(group.id, id, event.target.checked)
              }
            />
            <div
              style={{
                fontSize: "var(--tb-text-caption)",
                color: "var(--tb-color-secondary)",
              }}
            >
              {url}
            </div>
            <SidebarActions>
              <span role="status">
                {status === "connecting" && <Spinner />}
                {
                  {
                    "signed-out": secure ? "Signed out" : "Disconnected",
                    offline: "Offline",
                    connecting: "Connecting…",
                    connected: "Connected",
                  }[status]
                }
              </span>
              {status !== "connecting" &&
                (secure && signedOut ? (
                  <IconButton
                    label={"Sign in to " + name}
                    disabled={location.protocol !== "https:"}
                    icon={LogIn}
                    onClick={() => show({ action: "login", server })}
                  />
                ) : status !== "connected" ? (
                  <IconButton
                    label={"Reconnect " + name}
                    icon={RefreshCw}
                    onClick={() => void model.reconnect(id)}
                  />
                ) : null)}
              {secure && !signedOut && (
                <IconButton
                  label={"Sign out of " + name}
                  icon={LogOut}
                  onClick={() => void model.disconnect(id)}
                />
              )}
              <IconButton
                label={"Edit " + name}
                icon={Pencil}
                onClick={() => show({ action: "edit", server })}
              />
              <IconButton
                label={"Forget " + name}
                icon={Trash2}
                onClick={() => show({ action: "forget", server })}
              />
            </SidebarActions>
            {status === "connected" && (
              <Disclosure title="Available APIs">
                <Info rows={{ ...state.apis }} />
              </Disclosure>
            )}
            {state?.error && (
              <ValidationMessage>{state.error.message}</ValidationMessage>
            )}
          </section>
        );
      })}
      <Button variant="outlined" onClick={() => show("add")}>
        <ServerIcon aria-hidden />
        Add server
      </Button>
    </div>
  );
}
