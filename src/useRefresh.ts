import { useCallback, useEffect, useRef } from "react";
import { runtimeConfig } from "./runtimeConfig";

// Each filter change starts a new generation. Coalesce SSE bursts and polls.
export function useRefresh<T>(
  fetchData: () => Promise<T>,
  onData: (data: T) => void,
  onError: (error: string) => void,
  delay = 0,
) {
  const callbacks = useRef({ onData, onError });
  callbacks.current = { onData, onError };
  const trigger = useRef(() => {});
  useEffect(() => {
    let disposed = false,
      busy = false,
      queued = false;
    const refresh = async () => {
      if (disposed || document.hidden) return;
      if (busy) {
        queued = true;
        return;
      }
      busy = true;
      try {
        const value = await fetchData();
        if (!disposed) callbacks.current.onData(value);
      } catch (e) {
        if (!disposed) callbacks.current.onError(e instanceof Error ? e.message : String(e));
      } finally {
        busy = false;
        if (queued && !disposed) {
          queued = false;
          void refresh();
        }
      }
    };
    trigger.current = refresh;
    const first = setTimeout(refresh, delay);
    const timer = setInterval(refresh, runtimeConfig.dashboard.refreshIntervalSeconds * 1000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      disposed = true;
      clearTimeout(first);
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [fetchData, delay]);
  return useCallback(() => trigger.current(), []);
}
