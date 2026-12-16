import { useApi } from "@/components/apiContext";
import { useApiQuery } from "@/hooks/useApiQuery";
import { ApiError } from "@/lib/api";
import { apiServerKey, isAccessError } from "@/lib/queryClient";
import type { UiScreen } from "@/types";

export interface ModuleScreenEntry {
  module: string;
  revision: string;
  screen: UiScreen;
}

export function moduleError(error: unknown) {
  if (isAccessError(error) || (error instanceof ApiError && error.code === "permission_denied"))
    return "Module access denied.";
  if (error instanceof ApiError) {
    if (error.code === "incompatible_ui") return "Incompatible module interface.";
    if (error.code === "invalid_param") return "Check your input and try again.";
  }
  return "Module unavailable.";
}

export function useModuleCatalog() {
  const api = useApi();
  const query = useApiQuery({
    queryKey: [...apiServerKey(api.target), "module-ui"],
    queryFn: async ({ signal }) => {
      const catalog = await api.moduleUI.list(signal);
      if (!Array.isArray(catalog)) throw new Error("Invalid module catalog");
      return catalog.flatMap((entry) => {
        if (entry?.ui?.version !== 1 || !Array.isArray(entry.ui.screens)) return [];
        const { module, revision, ui } = entry;
        if (typeof module !== "string" || typeof revision !== "string") return [];
        return ui.screens
          .filter(
            (screen) =>
              typeof screen?.id === "string" &&
              typeof screen.title === "string" &&
              Array.isArray(screen.actions),
          )
          .map((screen) => ({ module, revision, screen }));
      });
    },
    refetchInterval: 5000,
    refetchOnReconnect: true,
  });
  const error = !api.ready || query.isError ? moduleError(query.error) : null;
  const screens: ModuleScreenEntry[] = error ? [] : (query.data ?? []);
  return { screens, loading: api.ready && query.isPending, error };
}

export function moduleLink({ module, screen }: ModuleScreenEntry) {
  return [
    `modules/${encodeURIComponent(module)}/${encodeURIComponent(screen.id)}`,
    `${screen.title} · ${module}`,
  ] as const;
}
