import type { UiRegistration, UiResult } from "@/types";
import type { Transport } from "./client";

export type * from "@/types/moduleUI";

interface ActionRequest {
  module: string;
  revision: string;
  screen: string;
  action: string;
  agent?: string;
  fields: Record<string, string>;
}

export function moduleUIApi(t: Transport) {
  return {
    list: (signal?: AbortSignal) => t.get<UiRegistration[]>("/api/module-ui", signal),
    run: (request: ActionRequest) => t.post<UiResult>("/api/module-ui/actions", request),
  };
}
