import type { ModuleContext, WorkspaceContext } from "@tariboy/ui-sdk";
import { threadList } from "./api";

export const actions = {
  rename: "Rename thread",
  settings: "Thread settings",
  unload: "Unload thread",
  delete: "Delete thread",
};

export function onThread(ctx: WorkspaceContext) {
  return (
    ctx.screen === "core.thread" &&
    !!ctx.apiAvailable?.({
      api: "core",
      version: threadList.version,
      serverId: ctx.serverId,
    })
  );
}

export function registerThreadActions(commands: ModuleContext["commands"]) {
  for (const [action, title] of Object.entries(actions)) {
    commands.register({
      id: action,
      title,
      when: onThread,
      execute: ({ serverId, params }, nav) =>
        nav.open("core.threadAction", {
          serverId,
          params: { id: params.id, action },
        }),
    });
  }
}
