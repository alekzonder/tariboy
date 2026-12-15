import { expect, test, waitForMainWindow } from "./fixture";

test("cold start opens the real Tauri Desktop workspace", async ({ desktop }) => {
  await expect(desktop.windowHandles()).resolves.toHaveLength(1);
  await waitForMainWindow(desktop);

  const titlebar = await desktop.findElement("css selector", '[data-testid="app-titlebar"]');
  await expect(desktop.elementText(titlebar)).resolves.toContain("Tariboy");
});
