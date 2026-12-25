import { usePreference } from "@tariboy/ui-sdk";

const fields = ["model", "effort", "permission_mode"] as const;
type Field = (typeof fields)[number];
type Saved = {
  lastHarness?: string;
  harnesses: Record<string, Partial<Record<Field, string>>>;
};
export type NewThreadSettings = Saved & {
  accept(harness: string, field?: Field, value?: string): void;
};

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function read(text: string): Saved {
  const saved: Saved = { harnesses: Object.create(null) };
  if (!text) return saved;
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    return saved;
  }
  if (!record(data) || !record(data.harnesses)) return saved;
  if (typeof data.lastHarness === "string")
    saved.lastHarness = data.lastHarness;
  for (const [name, entry] of Object.entries(data.harnesses)) {
    if (!record(entry)) continue;
    for (const field of fields) {
      const value = entry[field];
      if (
        Object.hasOwn(entry, field) &&
        typeof value === "string" &&
        value.trim()
      )
        (saved.harnesses[name] ??= {})[field] = value;
    }
  }
  return saved;
}

export function useNewThreadSettings(serverId: string): NewThreadSettings {
  const [text, save] = usePreference<string>("newThreadSettings/v1", "", {
    scope: "server",
    serverId,
    draft: true,
  });
  return {
    ...read(text),
    accept(harness, field, value) {
      if (field === "permission_mode" && !value) return;
      function update(previous: string) {
        const saved = read(previous);
        saved.lastHarness = harness;
        if (field) {
          if (value) (saved.harnesses[harness] ??= {})[field] = value;
          else delete saved.harnesses[harness]?.[field];
        }
        return JSON.stringify(saved);
      }
      // Another tab may have chosen the same policy again after a failed grant.
      if (field === "permission_mode")
        update.canRetry = (base: string, current: string) =>
          value !== "full-access" &&
          read(base).harnesses[harness]?.permission_mode ===
            read(current).harnesses[harness]?.permission_mode;
      save(update);
    },
  };
}
