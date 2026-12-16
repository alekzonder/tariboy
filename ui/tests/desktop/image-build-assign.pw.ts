import { expect, test, createTestImageSource, waitForMainWindow } from "./fixture";
import type { W3CClient } from "./w3c";

async function bodyText(desktop: W3CClient): Promise<string> {
  return desktop.execute<string>("return document.body ? document.body.innerText : '';");
}

async function openAddImage(desktop: W3CClient, action: "Build from directory" | "Import archive") {
  await desktop.execute(`window.location.hash = "#/library/images";`);
  await expect.poll(() => bodyText(desktop)).toContain("Add image");
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Add image']"),
  );
  await desktop.elementClick(
    await desktop.findElement("xpath", `//*[@role='menuitem' and normalize-space(.)='${action}']`),
  );
  await expect
    .poll(() => bodyText(desktop))
    .toContain(action === "Import archive" ? "Import runnable image" : action);
}

test("builds a transparent image from its original directory and assigns it to an existing agent", async ({
  desktop,
  desktopWorker,
}) => {
  const sourceDir = await createTestImageSource(desktopWorker.baseDir);
  await waitForMainWindow(desktop);
  await desktop.execute(`window.__imageSetup = "pending";
    window.__TAURI_INTERNALS__.invoke("daemon_status").then(async (status) => {
      const response = await fetch(status.base_url + "/api/agents", {
        method: "POST", headers: { "content-type": "application/json" },
        body: JSON.stringify({ image: "basic:latest", name: "image-select-e2e", harness: "stub" }),
      });
      const payload = await response.json();
      if (!response.ok || !payload.ok) throw new Error(payload?.error?.message || "agent create failed");
      window.__imageSetup = "ready";
    }).catch((error) => { window.__imageSetup = "failed: " + String(error); });`);
  await expect
    .poll(() => desktop.execute<string>("return window.__imageSetup || '';"), { timeout: 60_000 })
    .toBe("ready");

  await openAddImage(desktop, "Build from directory");
  // WebKit can drop the first keystrokes as focus moves between dialog fields.
  await desktop.execute(`
    const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set;
    for (const [label, value] of [["Image source directory", ${JSON.stringify(sourceDir)}], ["Image name", "transparent-e2e"]]) {
      const input = document.querySelector('input[aria-label="' + label + '"]');
      setValue.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    }
  `);
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Build']"),
  );
  await expect.poll(() => bodyText(desktop)).toContain("Build started");
  await desktop.elementClick(
    await desktop.findElement("css selector", '[data-slot="dialog-close"]'),
  );
  await expect
    .poll(() => desktop.execute<boolean>(`return !document.querySelector('[role="dialog"]');`))
    .toBe(true);
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Open operation']"),
  );
  await expect.poll(() => bodyText(desktop), { timeout: 60_000 }).toContain("succeeded");
  await desktop.execute(`window.location.hash = "#/library/images";`);
  await expect.poll(() => bodyText(desktop)).toContain("Show unused");
  await desktop.elementClick(
    await desktop.findElement("xpath", "//label[contains(.,'Show unused')]//input"),
  );
  await expect.poll(() => bodyText(desktop)).toContain("transparent-e2e");
  await desktop.elementClick(
    await desktop.findElement("xpath", "//a[normalize-space(.)='transparent-e2e']"),
  );
  await expect.poll(() => bodyText(desktop)).toContain(sourceDir);
  await expect
    .poll(async () => {
      try {
        return await desktop.elementText(
          await desktop.findElement("xpath", "//button[normalize-space(.)='Open in VS Code']"),
        );
      } catch {
        return "";
      }
    })
    .toBe("Open in VS Code");

  const sourceImagesRoute = await desktop.execute<string>("return window.location.hash;");
  await desktop.execute(`window.__desktopTransferTarget = "pending";
    window.__TAURI_INTERNALS__.invoke("image_transfer_target_test")
      .then(() => { window.__desktopTransferTarget = "ready"; })
      .catch((error) => { window.__desktopTransferTarget = "failed: " + String(error); });`);
  await expect
    .poll(() => desktop.execute<string>("return window.__desktopTransferTarget || '';"))
    .toBe("ready");
  await desktop.execute(`window.location.hash = "#/settings/hosts";`);
  await expect.poll(() => bodyText(desktop)).toContain("Desktop transfer target");
  await desktop.execute(`window.location.hash = ${JSON.stringify(sourceImagesRoute)};`);
  await expect.poll(() => bodyText(desktop)).toContain("transparent-e2e:latest");
  await expect
    .poll(() =>
      desktop.execute<boolean>(`const button = document.querySelector('button[aria-label="Upload to servers transparent-e2e:latest"]');
    return button instanceof HTMLButtonElement && !button.disabled;`),
    )
    .toBe(true);
  await desktop.elementClick(
    await desktop.findElement(
      "css selector",
      'button[aria-label="Upload to servers transparent-e2e:latest"]',
    ),
  );
  await desktop.elementClick(
    await desktop.findElement(
      "css selector",
      'input[aria-label="Transfer to Desktop transfer target"]',
    ),
  );
  await expect
    .poll(() =>
      desktop.execute<boolean>(`const button = [...document.querySelectorAll("button")]
    .find((candidate) => candidate.textContent?.trim() === "Start transfer");
    return button instanceof HTMLButtonElement && !button.disabled;`),
    )
    .toBe(true);
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Start transfer']"),
  );
  await expect.poll(() => bodyText(desktop)).toContain("Desktop transfer target: Already present");
  await expect
    .poll(() => desktop.execute<string>("return window.location.hash;"))
    .toBe(sourceImagesRoute);
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Cancel']"),
  );

  const exportStarted = await desktop.execute<boolean>(`window.__desktopImageArchive = null;
    window.__desktopImageDownloadName = "";
    const originalCreateObjectURL = URL.createObjectURL.bind(URL);
    URL.createObjectURL = (blob) => { window.__desktopImageArchive = blob; return originalCreateObjectURL(blob); };
    HTMLAnchorElement.prototype.click = function () { window.__desktopImageDownloadName = this.download; };
    const button = document.querySelector('button[aria-label="Export transparent-e2e:latest"]');
    if (!(button instanceof HTMLButtonElement)) return false;
    button.click();
    return true;`);
  expect(exportStarted).toBe(true);
  await expect
    .poll(() =>
      desktop.execute<number>(
        "return window.__desktopImageArchive ? window.__desktopImageArchive.size : 0;",
      ),
    )
    .toBeGreaterThan(0);
  await expect
    .poll(() => desktop.execute<string>("return window.__desktopImageDownloadName || '';"))
    .toBe("transparent-e2e-latest.tariboy-image.tar.gz");
  await expect
    .poll(() => bodyText(desktop))
    .toContain(
      "image transparent-e2e:latest saved to file transparent-e2e-latest.tariboy-image.tar.gz",
    );
  await openAddImage(desktop, "Import archive");
  const uploadStarted =
    await desktop.execute<boolean>(`const input = document.querySelector('input[aria-label="Import image archive"]');
    if (!(input instanceof HTMLInputElement) || !window.__desktopImageArchive) return false;
    const transfer = new DataTransfer();
    transfer.items.add(new File([window.__desktopImageArchive], "transparent-e2e-latest.tariboy-image.tar.gz", { type: "application/gzip" }));
    input.files = transfer.files;
    input.dispatchEvent(new Event("change", { bubbles: true }));
    return true;`);
  expect(uploadStarted).toBe(true);
  await expect.poll(() => bodyText(desktop)).toContain("Import image");
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Import image']"),
  );
  await expect.poll(() => bodyText(desktop)).toContain("image imported");

  await desktop.execute(
    `window.location.hash = "#/library/images/transparent-e2e/latest/template";`,
  );
  await expect.poll(() => bodyText(desktop)).toContain("Template");
  await expect.poll(() => bodyText(desktop)).toContain("identity");
  await expect.poll(() => bodyText(desktop)).toContain("./skills/loop/finish.md");

  await desktop.execute(`window.location.hash = "#/agents/local/image-select-e2e/configuration";`);
  await expect.poll(() => bodyText(desktop)).toContain("About");
  await expect
    .poll(() =>
      desktop.execute<string>(`return [...document.querySelectorAll("a")]
    .find((candidate) => candidate.textContent?.trim() === "basic:latest")?.getAttribute("href") || "";`),
    )
    .toBe("#/library/images/basic/latest?host=local");
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Advanced']"),
  );
  await expect.poll(() => bodyText(desktop)).toContain("Agent image");
  const selector = await desktop.findElement("css selector", 'button[aria-label="Agent image"]');
  await desktop.elementClick(selector);
  const option = await expect
    .poll(async () => {
      try {
        return await desktop.findElement(
          "xpath",
          "//*[@role='option' and normalize-space(.)='transparent-e2e:latest']",
        );
      } catch {
        return null;
      }
    })
    .not.toBeNull()
    .then(() =>
      desktop.findElement(
        "xpath",
        "//*[@role='option' and normalize-space(.)='transparent-e2e:latest']",
      ),
    );
  await desktop.elementClick(option);
  await expect.poll(() => bodyText(desktop)).toContain("Save changes");
  await desktop.elementClick(
    await desktop.findElement("xpath", "//button[normalize-space(.)='Save changes']"),
  );
  await expect.poll(() => bodyText(desktop)).toContain("Pending: transparent-e2e:latest");

  await desktop.execute(`window.__imageActivation = "pending";
    window.__TAURI_INTERNALS__.invoke("daemon_status").then(async (status) => {
      const exec = await fetch(status.base_url + "/api/agents/image-select-e2e/exec", {
        method: "POST", headers: { "content-type": "application/json" },
        body: JSON.stringify({ prompt: "verify activated image" }),
      });
      if (!exec.ok) throw new Error("iteration launch failed");
      const deadline = Date.now() + 60000;
      while (Date.now() < deadline) {
        const [assignmentResponse, iterationsResponse] = await Promise.all([
          fetch(status.base_url + "/api/agents/image-select-e2e/image"),
          fetch(status.base_url + "/api/agents/image-select-e2e/iterations"),
        ]);
        const assignment = await assignmentResponse.json();
        const iterations = await iterationsResponse.json();
        const rows = iterations?.result?.iterations || [];
        const latest = rows[rows.length - 1];
        const detailResponse = latest ? await fetch(status.base_url + "/api/agents/image-select-e2e/iterations/" + encodeURIComponent(latest.id)) : null;
        const detail = detailResponse ? await detailResponse.json() : null;
        if (assignment?.result?.current?.ref === "transparent-e2e:latest" &&
            detail?.result?.image_ref === "transparent-e2e:latest" && detail?.result?.prompt_template_sha256) {
          window.__imageActivation = "ready";
          return;
        }
        await new Promise((resolve) => setTimeout(resolve, 250));
      }
      throw new Error("activated image snapshot not observed");
    }).catch((error) => { window.__imageActivation = "failed: " + String(error); });`);
  await expect
    .poll(() => desktop.execute<string>("return window.__imageActivation || '';"), {
      timeout: 70_000,
    })
    .toBe("ready");
});
