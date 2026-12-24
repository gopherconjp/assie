const STATES = ["up", "silent", "down"] as const;
const MAX_TEXT = 100;
const MAX_ERRORS = 20;

export type State = (typeof STATES)[number];

export interface Deploy {
  state: string;
  version: string;
  at: string;
}

export interface Health {
  version: string;
  supervisorVersion: string;
  startedAt: string;
  deploy: Deploy | null;
  running: number;
  waiting: number;
  unanswered: number;
}

export interface Failure {
  at: string;
  kind: string;
}

export interface Report {
  state: State;
  lastAlive: string;
  health: Health | null;
  errors: Failure[];
}

export interface Entry {
  receivedAt: number;
  report: Report;
}

export interface Snapshot {
  build: string;
  now: number;
  entry: Entry | null;
}

type Fields = Record<string, unknown>;

const fields = (v: unknown): Fields | null => (typeof v === "object" && v ? (v as Fields) : null);
const text = (v: unknown): string => (typeof v === "string" ? v.slice(0, MAX_TEXT) : "");
const count = (v: unknown): number => (Number.isSafeInteger(v) ? Math.max(0, v as number) : 0);

function parseDeploy(v: unknown): Deploy | null {
  const d = fields(v);
  return d && { state: text(d.state), version: text(d.version), at: text(d.at) };
}

function parseHealth(v: unknown): Health | null {
  const h = fields(v);
  return (
    h && {
      version: text(h.version),
      supervisorVersion: text(h.supervisor_version),
      startedAt: text(h.started_at),
      deploy: parseDeploy(h.deploy),
      running: count(h.running),
      waiting: count(h.waiting),
      unanswered: count(h.unanswered),
    }
  );
}

function parseFailure(v: unknown): Failure {
  const e = fields(v);
  return { at: text(e?.at), kind: text(e?.kind) };
}

export function parseReport(body: string): Report | null {
  let r: Fields | null;
  try {
    r = fields(JSON.parse(body));
  } catch {
    return null;
  }
  const state = STATES.find((s) => s === r?.state);
  if (!r || !state) {
    return null;
  }
  return {
    state,
    lastAlive: text(r.last_alive),
    health: parseHealth(r.health),
    errors: (Array.isArray(r.errors) ? r.errors : []).slice(-MAX_ERRORS).map(parseFailure),
  };
}
