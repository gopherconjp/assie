export const QUIET_AFTER = 3 * 60 * 1000;
const KEEP = 7 * 24 * 60 * 60 * 1000;

export function shape({ state, health: h }) {
  return {
    state,
    parent: h?.supervisorVersion ?? "",
    version: h?.version ?? "",
    startedAt: h?.startedAt ?? "",
    deploy: h?.deploy?.state ?? "",
    next: h?.deploy?.version ?? "",
  };
}

export function prepare({ sql }) {
  sql.exec('CREATE TABLE IF NOT EXISTS runs ("since" INTEGER PRIMARY KEY, "until" INTEGER NOT NULL, "shape" TEXT NOT NULL)');
}

export function save({ sql, kv }, entry) {
  const at = entry.receivedAt;
  const now = JSON.stringify(shape(entry.report));
  const [last] = sql.exec('SELECT * FROM runs ORDER BY "since" DESC LIMIT 1').toArray();
  if (last?.shape === now && at - last.until <= QUIET_AFTER) {
    sql.exec('UPDATE runs SET "until" = ? WHERE "since" = ?', at, last.since);
  } else {
    sql.exec("INSERT OR REPLACE INTO runs VALUES (?, ?, ?)", at, at, now);
  }
  sql.exec('DELETE FROM runs WHERE "until" < ?', at - KEEP);
  kv.put("latest", entry);
}

export function load({ sql, kv }, from) {
  const runs = sql.exec('SELECT * FROM runs WHERE "until" >= ? ORDER BY "since"', from - QUIET_AFTER).toArray();
  return { entry: kv.get("latest"), runs: runs.map((r) => ({ since: r.since, until: r.until, ...JSON.parse(r.shape) })) };
}
