import type { ModuleContributionList, ModuleRoutes } from "../api-types.generated";
import type { Transport } from "./client";

export type * from "@/types/modules";

export function modulesApi(t: Transport) {
  return {
    getModuleContributions: () => t.get<ModuleContributionList>("/api/module-contributions"),
    getModuleStatus: async (name: string): Promise<Record<string, unknown>> => {
      const result =
        (await t.get<ModuleRoutes>(`/api/modules/${encodeURIComponent(name)}/routes`)) ?? {};
      const status = result.status;
      return status && typeof status === "object" && !Array.isArray(status)
        ? (status as Record<string, unknown>)
        : result;
    },
    runModuleAction: (name: string, action: string, data: Record<string, unknown>) =>
      t.post<Record<string, unknown>>(`/api/modules/${encodeURIComponent(name)}/action`, {
        name,
        action,
        data: JSON.stringify(data),
      }),
  };
}
