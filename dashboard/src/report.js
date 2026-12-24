const STATES = ["up", "silent", "down"];
const MAX_TEXT = 100;
const MAX_ERRORS = 20;

const text = (v) => (typeof v === "string" ? v.slice(0, MAX_TEXT) : "");
const count = (v) => (Number.isSafeInteger(v) && v >= 0 ? v : 0);

export function parseReport(body) {
  let r;
  try {
    r = JSON.parse(body);
  } catch {
    return null;
  }
  if (!STATES.includes(r?.state)) {
    return null;
  }
  const h = r.health;
  return {
    state: r.state,
    lastAlive: text(r.last_alive),
    health: h && {
      version: text(h.version),
      supervisorVersion: text(h.supervisor_version),
      startedAt: text(h.started_at),
      deploy: h.deploy && { state: text(h.deploy.state), version: text(h.deploy.version), at: text(h.deploy.at) },
      running: count(h.running),
      waiting: count(h.waiting),
      unanswered: count(h.unanswered),
    },
    errors: (Array.isArray(r.errors) ? r.errors : []).slice(-MAX_ERRORS).map((e) => ({ at: text(e?.at), kind: text(e?.kind) })),
  };
}
