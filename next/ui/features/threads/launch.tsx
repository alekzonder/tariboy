import { Environment, type FirstResources } from "./library/environment";
import { useRef, useState, type ReactNode } from "react";
import type { CoreThreadCreateParams } from "@tariboy/core-client";
import {
  ArrowUpRight,
  Check,
  Folder,
  FolderOpen,
  Server,
  ShieldCheck,
  ArrowLeft,
} from "lucide-react";
import {
  Button,
  Choice,
  Composer,
  ComposerArea,
  Field,
  HarnessMark,
  IconButton,
  Panel,
  Skeleton,
  SendButton,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  Link,
  serverName,
  useConnection,
  useMutation,
  usePreference,
  useServers,
  useWorkspaceContext,
  type ResourceRef,
} from "@tariboy/ui-sdk";
import { useNewThreadSettings } from "./new-thread-settings";
import { threadCreate } from "./api";
import { useFiles, type FirstAttachments } from "./attachments";
import { ActionError } from "./permissions";
import { harnessName, SessionChoices } from "./session";

export type Project = { serverId: string; server: string; cwd: string };
export function basename(path: string) {
  return path.split("/").filter(Boolean).at(-1) || "/";
}

function ChooseFolder({
  current,
  select,
  close,
}: {
  current?: Project;
  select: (p: Project, title: string) => void;
  close: () => void;
}) {
  const servers = useServers({ api: "core", version: threadCreate.version });
  const [id, server] = useState(current?.serverId ?? servers[0]?.id);
  const [path, change] = useState("");
  const [title, setTitle] = useState("");
  const valid = path.trim().startsWith("/") && servers.some((s) => s.id === id);
  return (
    <Panel title="Open directory" close={close}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (valid)
            select(
              {
                serverId: id,
                server: serverName(servers, id),
                cwd: path.trim(),
              },
              title.trim(),
            );
        }}
      >
        <div className="studio-field">
          Server
          <Choice
            label="Server"
            value={id}
            change={server}
            options={servers.map((s) => ({
              label: serverName(servers, s.id),
              value: s.id,
            }))}
          />
        </div>
        <Field label="Directory" stacked>
          <TextInput
            autoFocus
            required
            aria-describedby="path-help"
            value={path}
            onChange={(e) => change(e.target.value)}
            placeholder="/projects/my-app"
          />
        </Field>
        <p id="path-help">
          Enter an absolute path on {serverName(servers, id)}.
        </p>
        <Field label="Title" stacked>
          <TextInput
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="Optional"
          />
        </Field>
        <Button variant="action" disabled={!valid} type="submit">
          Use directory
        </Button>
      </form>
    </Panel>
  );
}

type LaunchProps = {
  projects: Project[];
  errors: string[];
  loading: boolean;
  recent?: ResourceRef;
  empty?: ReactNode;
  launch: (
    serverId: string,
    id: string,
    text: string,
    attachments?: FirstAttachments,
    resources?: FirstResources,
  ) => void;
};
export function Launch({
  projects,
  errors,
  loading,
  recent,
  empty,
  launch,
}: LaunchProps) {
  const servers = useServers({ api: "core", version: threadCreate.version });
  const [choice, choose] = useState<Project>();
  const [title, setTitle] = useState("");
  const [dialog, open] = useState(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const busy = useRef(false);
  const project =
    choice ?? projects.find((p) => servers.some((s) => s.id === p.serverId));
  // Live activity may reorder recent projects while the user is composing.
  if (project && !choice) choose(project);
  const cold = loading && !project;
  const resolving = cold && servers.length !== 1;
  const serverId = project?.serverId ?? servers[0]?.id ?? "";
  const server = serverName(servers, serverId);
  const { workspaceId } = useWorkspaceContext();
  const { profileId } = useConnection(serverId);
  const preferences = useNewThreadSettings(serverId);
  const [draft, write] = usePreference("newThread/" + workspaceId, "", {
    scope: "server",
    serverId,
    draft: true,
  });
  const selection = useFiles(
    serverId,
    server,
    JSON.stringify(["new", workspaceId, project?.cwd]),
    project?.cwd ?? "",
  );
  const content = draft.trim() || selection.files.length || selection.missing;
  const available = servers.some((s) => s.id === serverId);
  const { mutate, isPending, error } = useMutation(threadCreate, {
    serverId,
    strategy: "pending",
  });
  function select(p: Project, title = "") {
    choose({ cwd: p.cwd, server: p.server, serverId: p.serverId });
    setTitle(title);
    open(false);
    requestAnimationFrame(() => input.current?.focus());
  }
  async function create(
    {
      harness,
      model,
      effort,
      permission_mode,
      environment,
    }: Omit<CoreThreadCreateParams, "cwd">,
    clear: () => void,
    resources?: FirstResources,
  ) {
    if (
      selection.blocked ||
      !available ||
      !project ||
      busy.current ||
      isPending ||
      !permission_mode
    )
      return;
    busy.current = true;
    const message = draft.trim();
    const form = input.current;
    try {
      const { id } = await mutate({
        cwd: project.cwd,
        ...(environment && { environment }),
        harness,
        permission_mode,
        ...(model && { model }),
        ...(effort && { effort }),
        ...(title && { title }),
      });
      if (!form?.isConnected) return;
      clear();
      write("");
      const attachments = selection.files.length
        ? { files: selection.files, cwd: project.cwd }
        : undefined;
      if (resources) launch(serverId, id, message, attachments, resources);
      else if (attachments) launch(serverId, id, message, attachments);
      else launch(serverId, id, message);
      if (attachments) selection.change([]);
    } catch {
      // The mutation exposes its error next to the retained draft.
    } finally {
      busy.current = false;
    }
  }
  return (
    <div className="studio-start">
      <div className="studio-center">
        <h1>What are we working on?</h1>
        {!servers.length && !cold ? (
          <div className="studio-empty">
            <p>Connect a server in Workspace settings to start a thread.</p>
            {empty}
          </div>
        ) : (
          <>
            {(available || cold) && (
              <SessionChoices
                preferences={preferences}
                key={JSON.stringify([workspaceId, serverId, profileId])}
                serverId={serverId}
                server={server}
                cwd={project?.cwd ?? ""}
                busy={isPending}
              >
                {({
                  params,
                  ready,
                  harness,
                  model,
                  effort,
                  permissions,
                  feedback,
                }) => (
                  <ComposerArea
                    meta={
                      <>
                        <Button
                          className="studio-folder"
                          aria-label={cold ? "Loading directory…" : undefined}
                          data-placeholder={cold || undefined}
                          disabled={isPending || cold}
                          title={project?.cwd}
                          onClick={() => open(true)}
                        >
                          <FolderOpen />
                          <span>
                            {project
                              ? basename(project.cwd)
                              : "Select a directory"}
                          </span>
                          {project && <small>{server}</small>}
                        </Button>
                        <Choice
                          key={"permissions:" + params.harness}
                          className="picker"
                          {...permissions}
                          placeholder={cold || permissions.placeholder}
                        >
                          <ShieldCheck />
                        </Choice>
                      </>
                    }
                  >
                    <Environment
                      serverId={serverId}
                      cwd={project?.cwd ?? ""}
                      harness={params.harness}
                      draftKey={"newThread/" + workspaceId}
                      draft={draft}
                      setDraft={write}
                      disabled={isPending || resolving}
                    >
                      {(env) => {
                        const start = () =>
                          env.prepare(
                            (environment) =>
                              void create(
                                { ...params, environment },
                                env.clear,
                                env.firstResources(),
                              ),
                          );
                        return (
                          <>
                            <Composer
                              attachments={
                                cold
                                  ? {
                                      ...selection,
                                      locked: true,
                                      unavailable: undefined,
                                    }
                                  : selection
                              }
                              label="Message"
                              value={resolving ? "" : draft}
                              change={env.change}
                              completion={env.completion}
                              inputRef={input}
                              disabled={isPending || resolving}
                              placeholder="Describe a task or ask a question…"
                              submit={() => {
                                if (ready && content) start();
                              }}
                            >
                              <Choice
                                className="picker"
                                {...harness}
                                placeholder={cold || harness.placeholder}
                              >
                                <HarnessMark
                                  name={harnessName(params.harness)}
                                />
                              </Choice>
                              <Choice
                                key={"model:" + params.harness}
                                className="picker model"
                                {...model}
                                placeholder={cold || model.placeholder}
                              />
                              <Choice
                                key={"effort:" + params.harness}
                                className="picker"
                                {...effort}
                                placeholder={cold || effort.placeholder}
                              />
                              {content ? (
                                <SendButton
                                  label="Start thread and send"
                                  busy={isPending}
                                  disabled={
                                    !ready || selection.blocked || env.blocked
                                  }
                                />
                              ) : (
                                <IconButton
                                  variant="send"
                                  icon={ArrowUpRight}
                                  label="Create empty thread"
                                  busy={isPending}
                                  disabled={
                                    !ready || selection.blocked || env.blocked
                                  }
                                  onClick={() => start()}
                                />
                              )}
                            </Composer>
                            {env.panel}
                          </>
                        );
                      }}
                    </Environment>
                    {feedback}
                    {error && (
                      <ActionError
                        server={server}
                        error={error}
                        message="Could not confirm creation. Check the thread list before trying again."
                      />
                    )}
                  </ComposerArea>
                )}
              </SessionChoices>
            )}
            {project && !available && (
              <ValidationMessage>
                {project.server} is unavailable. Select another project or
                reconnect.
              </ValidationMessage>
            )}
            <section className="studio-projects">
              <div className="line">
                <h2>Recent projects</h2>
                <Button disabled={isPending} onClick={() => open(true)}>
                  <FolderOpen />
                  Open directory
                </Button>
              </div>
              {projects.map((p) => {
                const active =
                  project?.serverId === p.serverId && project.cwd === p.cwd;
                const name = basename(p.cwd);
                return (
                  <Button
                    className="item"
                    key={JSON.stringify([p.serverId, p.cwd])}
                    aria-pressed={active}
                    disabled={isPending}
                    onClick={() => select(p)}
                    title={p.cwd}
                  >
                    <Folder />
                    <strong>{name}</strong>
                    <span>{p.cwd}</span>
                    <small>
                      <Server />
                      {p.server}
                    </small>
                    {active ? <Check /> : <ArrowUpRight />}
                  </Button>
                );
              })}
              {cold && <Skeleton label="Loading projects…" rows={3} />}
              {!cold && !projects.length && !project && (
                <p>Open a project directory on a server to begin.</p>
              )}
            </section>
          </>
        )}
        {!!errors.length && (
          <p role="status">
            {errors.join(", ")} unavailable. Check Workspace settings.
          </p>
        )}
        {recent && (
          <Link
            className="studio-return"
            screen="core.thread"
            serverId={recent.serverId}
            params={{ id: recent.id }}
          >
            <ArrowLeft />
            Return to last thread
          </Link>
        )}
        {dialog && (
          <ChooseFolder
            current={project}
            select={select}
            close={() => open(false)}
          />
        )}
      </div>
    </div>
  );
}
