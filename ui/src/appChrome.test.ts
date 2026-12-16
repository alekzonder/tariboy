import { describe, expect, it } from "vitest";
import { sidebarRoute } from "./appChrome";

describe("sidebarRoute", () => {
  it.each([
    ["/", true],
    ["/tasks", true],
    ["/inbox", true],
    ["/activity", true],
    ["/agents/local/a/console", true],
    ["/servers/local/images", true],
    ["/library/images", true],
    ["/library/sources/tariboy", true],
    ["/settings/hosts", true],
    ["/settings/maintenance/operations/3", true],
    ["/metrics", true],
    ["/metrics/compare", true],
    ["/modules", true],
    ["/modules/demo/page", true],
    ["/modulesx", false],
    ["/metricsx", false],
    ["/settingsx", false],
    ["/app-settings", false],
    ["/agents", false],
    ["/tasksx", false],
  ])("reads %s as %s", (pathname, expected) => {
    expect(sidebarRoute(pathname)).toBe(expected);
  });
});
