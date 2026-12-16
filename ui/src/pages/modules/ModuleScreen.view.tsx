import type { FormEvent, ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { UiAction, UiScreen, UiResult } from "@/types";

export function ScreenView({
  module,
  screen,
  children,
}: {
  module: string;
  screen: UiScreen;
  children: ReactNode;
}) {
  return (
    <section className="max-w-2xl space-y-4 p-4 text-body wrap-anywhere">
      <header>
        <p className="text-ui text-muted-foreground">
          Module · <span>{module}</span>
        </p>
        <h2 className="text-title font-semibold">{screen.title}</h2>
        {screen.description && <p>{screen.description}</p>}
      </header>
      {children}
    </section>
  );
}

interface ActionProps {
  action: UiAction;
  state: UiResult | string | null;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}

export function ActionView({ action, state, onSubmit }: ActionProps) {
  const pending = state === "pending";
  return (
    <form autoComplete="off" className="space-y-3 rounded-panel border p-3" onSubmit={onSubmit}>
      {(action.fields ?? []).map((field) => (
        <Label className="grid gap-1" key={field.name}>
          {field.label}
          <Input name={field.name} required={field.required} maxLength={4096} disabled={pending} />
        </Label>
      ))}
      <Button type="submit" disabled={pending}>
        {pending ? "Working…" : action.label}
      </Button>
      {typeof state === "string" && !pending && (
        <p role="alert" className="text-destructive">
          {state}
        </p>
      )}
      {state && typeof state === "object" && (
        <div role="status" className="whitespace-pre-wrap">
          <p>{state.message}</p>
          <dl>
            {state.items?.map(({ label, value }, index) => (
              <div key={index}>
                <dt className="font-medium">{label}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
        </div>
      )}
    </form>
  );
}
