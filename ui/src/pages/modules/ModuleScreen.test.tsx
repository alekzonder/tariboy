import { QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ApiProvider } from "@/components/ApiProvider";
import { ApiError } from "@/lib/api";
import { createQueryClient } from "@/lib/queryClient";
import { fakeApi } from "@/test/api";
import { ModuleScreen } from "./ModuleScreen";
import { useModuleCatalog } from "./useModuleCatalog";

const markup = "<img src=x onerror=alert(1)>";
const entry = {
  module: "demo",
  revision: "first",
  screen: {
    id: "hello",
    slot: "agent",
    title: markup,
    description: "[text](file:///tmp)",
    actions: [
      {
        id: "save",
        command: "save",
        label: "Save",
        fields: [
          { name: "text", label: "Text", required: true },
          { name: "extra", label: "Extra" },
        ],
      },
    ],
  },
};
const remote = { id: "remote", label: "Remote", baseURL: "https://remote.example", token: "" };
const submit = () => {
  fireEvent.change(screen.getByLabelText("Text"), { target: { value: "hello" } });
  fireEvent.click(screen.getByRole("button"));
};

it("shows only text, submitting only declared inputs and IDs on demand", async () => {
  const run = vi
    .fn()
    .mockResolvedValue({ message: "Saved", items: [{ label: "Result", value: markup }] });
  const api = fakeApi({ moduleUI: { run } });
  const { container } = render(
    <ApiProvider client={api}>
      <ModuleScreen {...entry} agent="amy" />
    </ApiProvider>,
  );
  expect(screen.getByText("demo")).toBeVisible();
  expect(screen.getByRole("heading")).toHaveTextContent(markup);
  expect(run).not.toHaveBeenCalled();
  submit();
  await screen.findByText("Saved");
  expect(screen.getAllByText(markup)).toHaveLength(2);
  expect(container.querySelector("img,a")).toBeNull();
  expect(run).toHaveBeenCalledExactlyOnceWith({
    module: "demo",
    revision: "first",
    screen: "hello",
    action: "save",
    agent: "amy",
    fields: { text: "hello" },
  });
});

it.each(["host", "revision", "agent", "screen"])(
  "clears forms and results on %s changes",
  async (change) => {
    const run = vi.fn().mockResolvedValue({ message: "Saved" });
    const local = fakeApi({ moduleUI: { run } });
    const ui = (next: boolean) => (
      <ApiProvider client={next && change === "host" ? fakeApi({}, remote) : local}>
        <ModuleScreen
          {...entry}
          revision={next && change === "revision" ? "second" : "first"}
          agent={next && change === "agent" ? "bob" : "amy"}
          screen={next && change === "screen" ? { ...entry.screen, id: "other" } : entry.screen}
        />
      </ApiProvider>
    );
    const { rerender } = render(ui(false));
    submit();
    await screen.findByText("Saved");
    rerender(ui(true));
    expect(screen.getByLabelText("Text")).toHaveValue("");
    expect(screen.queryByText("Saved")).toBeNull();
  },
);

it.each([
  ["permission_denied", /access denied/i],
  ["incompatible_ui", /incompatible/i],
  ["network_error", /unavailable/i],
] as const)("reports %s without retries", async (code, message) => {
  const run = vi.fn().mockRejectedValue(new ApiError(0, code, "private details"));
  render(
    <ApiProvider client={fakeApi({ moduleUI: { run } })}>
      <ModuleScreen {...entry} agent="amy" />
    </ApiProvider>,
  );
  submit();
  expect(screen.getByRole("button")).toBeDisabled();
  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expect(run).toHaveBeenCalledTimes(1);
});

function Catalog() {
  const { screens, error } = useModuleCatalog();
  return <div>{error ?? screens.map((item) => item.module)}</div>;
}
it("drops withdrawn catalogs and ignores unknown versions", async () => {
  const list = vi
    .fn()
    .mockResolvedValueOnce(
      [1, 2].map((version) => ({
        module: "demo" + version,
        revision: "first",
        ui: { version, screens: [entry.screen] },
      })),
    )
    .mockResolvedValueOnce([]);
  const client = createQueryClient();
  render(
    <ApiProvider client={fakeApi({ moduleUI: { list } })}>
      <QueryClientProvider client={client}>
        <Catalog />
      </QueryClientProvider>
    </ApiProvider>,
  );
  await screen.findByText("demo1");
  expect(screen.queryByText(/demo2/)).toBeNull();
  await client.invalidateQueries();
  await waitFor(() => expect(screen.queryByText("demo1")).toBeNull());
});
