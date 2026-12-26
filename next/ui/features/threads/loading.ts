import { useLayoutEffect, useRef } from "react";

// Display only. Callers must validate against the current response.
export function useWhileLoading<T>(key: string, value: T, loading: boolean) {
  const last = useRef<{ key: string; value: T }>(undefined);
  useLayoutEffect(() => {
    if (!loading) last.current = { key, value };
    else if (last.current?.key !== key) last.current = undefined;
  });
  return loading && last.current?.key === key ? last.current.value : value;
}
