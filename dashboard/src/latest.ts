import type { Snapshot } from "./report";

const TIMEOUT = 30 * 1000;

export async function fetchLatest(build: string): Promise<Snapshot | "reload"> {
  const res = await fetch("/latest", {
    redirect: "manual",
    signal: AbortSignal.timeout(TIMEOUT),
  });
  if (res.type === "opaqueredirect" || res.status === 401 || res.status === 403) return "reload";
  if (!res.ok) throw new Error(`/latest: ${res.status}`);
  const fresh = await res.json<Snapshot>();
  return fresh.build === build ? fresh : "reload";
}
