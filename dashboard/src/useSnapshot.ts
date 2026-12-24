import { useEffect, useState } from "react";
import { fetchLatest } from "./latest";
import type { Snapshot } from "./report";

const EVERY = 60 * 1000;

export function useSnapshot(initial: Snapshot): { snapshot: Snapshot; stale: boolean } {
  const [snapshot, setSnapshot] = useState(initial);
  const [stale, setStale] = useState(false);

  useEffect(() => {
    async function refresh() {
      if (document.hidden) return;
      try {
        const fresh = await fetchLatest(initial.build);
        if (fresh === "reload") {
          location.reload();
          return;
        }
        setSnapshot(fresh);
        setStale(false);
      } catch {
        setStale(true);
      }
    }
    const timer = setInterval(refresh, EVERY);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [initial.build]);

  return { snapshot, stale };
}
