import { describe, expect, it } from "vitest";
import { newAgentDraft } from "../agentCreateDraft";
import * as specModule from "./createAgentSpec";

describe("buildCreateAgentSpec", () => {
  it("preserves typed settings while applying bare and schema-v2 rules", () => {
    const draft = {
      ...newAgentDraft("worker:latest"),
      name: " worker ",
      cwd: " /work ",
      createCwd: true,
      interactive: false,
      capabilities: ["git"],
      envText: '{"KEY":"value"}',
    };
    expect(specModule.buildCreateAgentSpec(draft, true, true)).toMatchObject({
      name: "worker",
      cwd: "/work",
      create_cwd: true,
      interactive: true,
      env: { KEY: "value" },
      interval_s: 0,
      messages_batch: 10,
    });
    expect(specModule.buildCreateAgentSpec(draft, true, true)).not.toHaveProperty("capabilities");
    expect(specModule.buildCreateAgentSpec(draft, false, false).capabilities).toEqual(["git"]);
  });

  it("sends an empty cwd for a managed folder", () => {
    const draft = { ...newAgentDraft("worker:latest"), cwd: "/work", createCwd: true };
    const spec = specModule.buildCreateAgentSpec({ ...draft, managedFolder: true }, false, false);
    expect(spec.cwd).toBe("");
    expect(spec).not.toHaveProperty("create_cwd");
  });

  it("rejects invalid environment values and fractional numbers", () => {
    const draft = newAgentDraft();
    expect(() =>
      specModule.buildCreateAgentSpec({ ...draft, envText: '{"KEY":3}' }, false, false),
    ).toThrow("values are strings");
    expect(() =>
      specModule.buildCreateAgentSpec({ ...draft, messagesBatch: "1.5" }, false, false),
    ).toThrow("Message batch size must be a whole number");
  });
});
