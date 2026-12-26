import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import type { SchemaCoreThreadEvent } from "@tariboy/core-client";
import { RpcError } from "@tariboy/client";
import { Permissions } from "./permissions";

afterEach(cleanup);
const id = "thread";
const option = {
  id: "acceptForSession",
  decision: "allow",
  label: "Allow for this session",
  scope: "session",
};
const event: SchemaCoreThreadEvent = {
  Kind: "permission",
  PermissionID: "req1",
  Category: "read",
  Detail: "CHANGELOG.md",
  Options: [option],
  Choices: ["deny"],
  Text: "sensitive input",
  Command: "sensitive command",
  Status: "",
  ItemID: "",
  Seq: BigInt(1),
  SessionID: "",
  RequestID: "",
};
const request = {
  id,
  permissions: [event],
  server: "Studio A",
  refresh: vi.fn(),
  respond: vi.fn(),
};
const allow = () => screen.getByRole("button", { name: option.label });

test("respondOnce", () => {
  const respond = vi.fn(() => new Promise<never>(() => {}));
  render(<Permissions {...request} respond={respond} />);
  expect(screen.getByText(event.Detail!)).toBeTruthy();
  expect(screen.queryByText(/sensitive|deny/i)).toBeNull();
  fireEvent.click(allow());
  fireEvent.click(allow());
  expect(allow().hasAttribute("disabled")).toBe(true);
  expect(allow().getAttribute("aria-busy")).toBe("true");
  expect(respond).toHaveBeenCalledOnce();
  expect(respond).toHaveBeenCalledWith({
    id,
    permission: event.PermissionID,
    choice: option.id,
  });
});

test("resolvedElsewhere", () => {
  const view = render(<Permissions {...request} />);
  allow().focus();
  view.rerender(<Permissions {...request} permissions={[]} />);
  expect(screen.queryByRole("button")).toBeNull();
  expect(screen.queryByText(/allowed|approved|denied/i)).toBeNull();
});

test("offline and legacy requests never offer invented choices", () => {
  render(
    <Permissions
      {...request}
      disabled
      permissions={[
        event,
        {
          ...event,
          PermissionID: "req2",
          Detail: undefined,
          Options: undefined,
        },
      ]}
    />,
  );
  expect(allow().hasAttribute("disabled")).toBe(true);
  expect(allow().getAttribute("aria-busy")).toBeNull();
  expect(screen.getByText("Tool details unavailable")).toBeTruthy();
  expect(screen.getAllByRole("button")).toHaveLength(1);
});

test("stale decision rereads and retires only that request", async () => {
  const second = { ...event, PermissionID: "req2", Detail: "README.md" };
  const respond = vi.fn().mockRejectedValue(
    new RpcError(-32000, "Stale decision", {
      error: {
        code: "thread.busy",
        hint: "Check the list",
        details: { secret: "private" },
      },
      request_id: "req_123",
    }),
  );
  const refresh = vi.fn().mockResolvedValue({ permissions: [second] });
  render(
    <Permissions
      {...request}
      respond={respond}
      refresh={refresh}
      permissions={[event, second]}
    />,
  );
  fireEvent.click(screen.getAllByRole("button")[0]);
  await waitFor(() => expect(screen.queryByText(event.Detail!)).toBeNull());
  expect(refresh).toHaveBeenCalledWith({ id });
  expect(respond).toHaveBeenCalledOnce();
  expect(screen.getByText("README.md")).toBeTruthy();
  expect(allow().hasAttribute("disabled")).toBe(false);
  expect(screen.queryByText(/private|approved|denied/i)).toBeNull();
});

test("unconfirmed response shows only public diagnostic fields and the server", async () => {
  const respond = vi.fn().mockRejectedValue(
    new RpcError(-32000, "Stale decision", {
      error: {
        code: "thread.busy",
        hint: "Check the list",
        details: { secret: "private" },
      },
      request_id: "req_123",
    }),
  );
  render(
    <Permissions
      {...request}
      respond={respond}
      refresh={vi.fn().mockResolvedValue({ permissions: [event] })}
    />,
  );
  fireEvent.click(allow());
  await screen.findByRole("alert");
  for (const value of ["thread.busy", "Check the list", "Studio A", "req_123"])
    expect(screen.getByText(value)).toBeTruthy();
  expect(screen.queryByText(/private|approved|denied/i)).toBeNull();
});

test("a fresh read retires all decisions resolved in another client", async () => {
  const respond = vi.fn().mockRejectedValue(new Error("Already resolved"));
  const refresh = vi.fn().mockResolvedValue({});
  render(
    <Permissions
      {...request}
      permissions={[event, { ...event, PermissionID: "req2" }]}
      respond={respond}
      refresh={refresh}
    />,
  );
  fireEvent.click(screen.getAllByRole("button")[0]);
  await waitFor(() => expect(screen.queryAllByRole("button")).toHaveLength(0));
  expect(refresh).toHaveBeenCalledOnce();
  expect(screen.queryByText(/allowed|approved|denied/i)).toBeNull();
});

test("a fresh read may not retire requests confirmed by a newer watch", async () => {
  const result = Promise.withResolvers<object>();
  const refresh = vi.fn().mockReturnValue(result.promise);
  const props = {
    ...request,
    respond: vi.fn().mockRejectedValue(new Error("Stale")),
    refresh,
  };
  const view = render(<Permissions {...props} />);
  fireEvent.click(allow());
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  view.rerender(
    <Permissions
      {...props}
      permissions={[event, { ...event, PermissionID: "req2" }]}
    />,
  );
  result.resolve({});
  await waitFor(() =>
    expect(document.querySelector("button[aria-busy=true]")).toBeNull(),
  );
  expect(screen.getAllByRole("button")).toHaveLength(2);
});

test("a fresh read reconciles a watch received before the write failed", async () => {
  const write = Promise.withResolvers<never>();
  const second = { ...event, PermissionID: "req2" };
  const props = {
    ...request,
    respond: vi.fn().mockReturnValue(write.promise),
    refresh: vi.fn().mockResolvedValue({ permissions: [] }),
  };
  const view = render(<Permissions {...props} permissions={[event, second]} />);
  fireEvent.click(screen.getAllByRole("button")[0]);
  view.rerender(<Permissions {...props} permissions={[second]} />);
  expect(allow().hasAttribute("disabled")).toBe(true);
  expect(allow().getAttribute("aria-busy")).toBeNull();
  write.reject(new Error("Stale"));
  await waitFor(() => expect(screen.queryByRole("button")).toBeNull());
  expect(props.refresh).toHaveBeenCalledOnce();
});
