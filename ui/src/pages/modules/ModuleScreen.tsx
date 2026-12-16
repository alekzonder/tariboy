import { useState, type FormEvent } from "react";
import { useApi } from "@/components/apiContext";
import type { UiAction, UiResult } from "@/types";
import { moduleError, type ModuleScreenEntry } from "./useModuleCatalog";
import { ActionView, ScreenView } from "./ModuleScreen.view";

type Props = ModuleScreenEntry & { agent?: string };

export function ModuleScreen(props: Props) {
  const { target } = useApi();
  const { module, revision, screen, agent } = props;
  const key = JSON.stringify([target?.id, target?.baseURL, module, revision, screen.id, agent]);
  if ((screen.slot === "agent") !== !!agent) return <p role="alert">Module unavailable.</p>;
  return (
    <ScreenView module={module} screen={screen}>
      {screen.actions.map((action) => (
        <ModuleAction key={key + action.id} {...props} action={action} />
      ))}
    </ScreenView>
  );
}

function ModuleAction({ module, revision, screen, agent, action }: Props & { action: UiAction }) {
  const api = useApi();
  const [state, setState] = useState<UiResult | string | null>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (state === "pending") return;
    const data = new FormData(event.currentTarget);
    const fields = Object.fromEntries(
      (action.fields ?? []).flatMap((field) => {
        const value = String(data.get(field.name) ?? "");
        return value.trim() ? [[field.name, value]] : [];
      }),
    );
    setState("pending");
    try {
      setState(
        await api.moduleUI.run({
          module,
          revision,
          screen: screen.id,
          action: action.id,
          agent,
          fields,
        }),
      );
    } catch (error) {
      setState(moduleError(error));
    }
  }
  return <ActionView action={action} onSubmit={submit} state={state} />;
}
