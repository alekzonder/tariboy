import { render } from "@testing-library/react";
import { expect, test } from "vitest";
import { MarkdownReply } from "./conversation";

test("only external web links in replies open in a new tab", () => {
  const { getByText } = render(
    <MarkdownReply>
      {`[docs](https://example.org) http://example.org [cdn](//example.org)
      [home](${location.origin}/) [local](/w/) [section](#details)`}
    </MarkdownReply>,
  );
  for (const label of ["docs", "http://example.org", "cdn"]) {
    expect(getByText(label).getAttribute("target")).toBe("_blank");
    expect(getByText(label).getAttribute("rel")).toContain("noopener");
  }
  for (const label of ["home", "local", "section"]) {
    expect(getByText(label).hasAttribute("target")).toBe(false);
  }
});
