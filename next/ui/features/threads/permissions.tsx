import { useLayoutEffect, useRef, useState } from "react";
import { RpcError } from "@tariboy/client";
import type {
  CoreThreadGetParams,
  CoreThreadGetResult,
  CoreThreadRespondParams,
  SchemaCoreThreadEvent,
} from "@tariboy/core-client";
import {
  Button,
  Disclosure,
  Info,
  ValidationMessage,
} from "@tariboy/design-system";
import { diagnosticFields } from "@tariboy/ui-sdk";

export function ActionError({
  server,
  error,
  message,
}: {
  server: string;
  error: unknown;
  message?: string;
}) {
  const fields =
    error instanceof RpcError
      ? { Code: String(error.code), ...diagnosticFields(error.data) }
      : {};
  return (
    <div style={{ overflowWrap: "anywhere" }}>
      <ValidationMessage>
        {message ?? (error instanceof Error ? error.message : "Action failed.")}
      </ValidationMessage>
      <Disclosure title="Error details">
        <Info rows={{ Server: server, ...fields }} />
      </Disclosure>
    </div>
  );
}

export type DecisionActions = {
  isPending?: boolean;
  respond: (params: CoreThreadRespondParams) => Promise<unknown>;
  refresh: (params: CoreThreadGetParams) => Promise<CoreThreadGetResult>;
};
export function Permissions({
  id,
  permissions,
  server,
  disabled,
  respond,
  refresh,
}: DecisionActions & {
  id: string;
  permissions: SchemaCoreThreadEvent[];
  server: string;
  disabled?: boolean;
}) {
  const busy = useRef(false);
  const latest = useRef(permissions);
  useLayoutEffect(() => {
    latest.current = permissions;
  }, [permissions]);
  const [pending, setPending] = useState<{
    permission: string;
    choice: string;
  }>();
  const [retired, retire] = useState<string[]>([]);
  const [checked, setChecked] = useState<{
    snapshot: SchemaCoreThreadEvent[];
    pending: Set<string>;
  }>();
  const [failure, setFailure] = useState<{
    permission: string;
    error: unknown;
  }>();
  async function answer(permission: string, choice: string) {
    if (busy.current || disabled) return;
    busy.current = true;
    setPending({ permission, choice });
    setFailure(undefined);
    try {
      await respond({ id, permission, choice });
      retire((ids) => [...ids, permission]);
    } catch (error) {
      try {
        const snapshot = latest.current;
        const current = await refresh({ id });
        // A later watch snapshot supersedes this read, even if it arrived first.
        const pending = new Set(
          current.permissions?.map((p) => p.PermissionID),
        );
        setChecked({ snapshot, pending });
        if (!pending.has(permission)) return;
      } catch {
        // Keep the original write error. Only a fresh list can confirm the outcome.
      }
      setFailure({ permission, error });
    } finally {
      busy.current = false;
      setPending(undefined);
    }
  }
  return permissions.map(
    ({ PermissionID, Options, Category, Detail }, index) =>
      retired.includes(PermissionID) ||
      (checked?.snapshot === permissions &&
        !checked.pending.has(PermissionID)) ? null : (
        <section
          tabIndex={-1}
          data-index={index}
          className="permission"
          aria-label={
            "Permission " + (index + 1) + " · " + (Category || "Tool")
          }
          key={PermissionID}
        >
          <strong>
            Permission · {Category || "Tool"}
            {permissions.length > 1 &&
              " · " + (index + 1) + " of " + permissions.length}
          </strong>
          <p>{Detail?.trim() || "Tool details unavailable"}</p>
          {Options?.length ? (
            <div
              className="line"
              style={{ flexWrap: "wrap", justifyContent: "flex-start" }}
            >
              {Options.map((option) => (
                <Button
                  key={option.id}
                  variant="outlined"
                  busy={
                    pending?.permission === PermissionID &&
                    pending.choice === option.id
                  }
                  disabled={disabled || !!pending || !PermissionID}
                  onClick={() => void answer(PermissionID, option.id)}
                >
                  {option.label}
                  {!option.label.toLowerCase().includes(option.scope) && (
                    <small>{option.scope}</small>
                  )}
                </Button>
              ))}
            </div>
          ) : (
            <small>No verified options available. Check the harness.</small>
          )}

          {failure?.permission === PermissionID && (
            <ActionError
              error={failure.error}
              server={server}
              message="Response unconfirmed. Check the current request."
            />
          )}
        </section>
      ),
  );
}
