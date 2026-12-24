import { esc, time } from "./format.js";
import { QUIET_AFTER, shape } from "./history.js";

const MINUTE = 60 * 1000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const JST = 9 * HOUR;

export const RANGES = {
  "1h": { label: "1 時間", span: HOUR, tick: 15 * MINUTE },
  "6h": { label: "6 時間", span: 6 * HOUR, tick: HOUR },
  "24h": { label: "24 時間", span: DAY, tick: 4 * HOUR },
  "7d": { label: "7 日", span: 7 * DAY, tick: DAY },
};

const UNKNOWN = { tone: "quiet", label: "不明" };
const STATES = {
  up: { tone: "good", label: "動作中" },
  silent: { tone: "warn", label: "応答なし" },
  down: { tone: "bad", label: "停止中" },
};
const DEPLOYS = {
  preparing: { tone: "warn", label: "起動中" },
  waiting: { tone: "info", label: "切り替え待ち" },
  failed: { tone: "bad", label: "デプロイ失敗" },
};

const ROWS = [
  { name: "親プロセス", pick: (r) => ({ ...(r.state === "up" ? STATES.up : UNKNOWN), version: r.parent }) },
  { name: "ワーカー", pick: (r) => ({ ...STATES[r.state], version: r.version, startedAt: r.startedAt }) },
  {
    name: "新ワーカー",
    pick: (r) => {
      if (!r.deploy) return { tone: "none", label: "デプロイなし", version: "" };
      const known = r.state === "up" || r.deploy === "failed";
      return { ...(known ? (DEPLOYS[r.deploy] ?? { tone: "quiet", label: r.deploy }) : UNKNOWN), version: r.next };
    },
  },
];

function spans(runs, from, now) {
  const found = [];
  let end = from;
  const add = (until, run) => {
    if (until > end) found.push({ since: end, until, run });
    end = Math.max(end, until);
  };
  runs.forEach((run, i) => {
    add(run.since);
    const next = runs[i + 1]?.since ?? now;
    add(next - run.until <= QUIET_AFTER ? next : run.until, run);
  });
  add(now);
  return found;
}

function bars(found, pick) {
  const merged = [];
  for (const { since, until, run } of found) {
    const look = run ? pick(run) : { ...UNKNOWN, label: "報告なし", version: "" };
    const last = merged.at(-1);
    if (last && JSON.stringify(last.look) === JSON.stringify(look)) last.until = until;
    else merged.push({ since, until, look });
  }
  return merged;
}

function lasted(ms) {
  const minutes = Math.round(ms / MINUTE);
  if (minutes < 1) return "1 分未満";
  const parts = [[Math.floor(minutes / 1440), "日"], [Math.floor(minutes / 60) % 24, "時間"], [minutes % 60, "分"]];
  return parts.filter(([n]) => n).map(([n, unit]) => `${n} ${unit}`).join(" ");
}

function bar({ since, until, look }, name) {
  const size = `style="flex-grow:${Math.max(1, Math.round((until - since) / 1000))}"`;
  if (look.tone === "none") return `<span class="bar none" ${size}></span>`;
  const title = [name, look.version, look.label].filter(Boolean).join(" ");
  const started = look.startedAt ? `・${time(look.startedAt)} 起動` : "";
  return `<span class="bar ${look.tone}" tabindex="0" ${size}><span class="fit"><span>${esc(look.version || look.label)}</span></span><span class="tip"><b>${esc(title)}</b><br>${esc(`${time(since)} 〜 ${time(until)}（${lasted(until - since)}）${started}`)}</span></span>`;
}

function ticks(from, now, { span, tick }) {
  const found = [];
  for (let t = Math.ceil((from + JST) / tick) * tick - JST; t < now; t += tick) {
    const left = ((t - from) / span) * 100;
    const [day, clock] = time(t).split(" ");
    const label = left > 4 && left < 96 ? (tick === DAY ? day : clock) : "";
    found.push(`<span class="tick" style="left:${left.toFixed(2)}%">${esc(label)}</span>`);
  }
  return found.join("");
}

export function timeline(report, runs, alive, now, range) {
  const { span } = RANGES[range];
  const from = now - span;
  const found = spans(runs, from, now);
  const rows = ROWS.map(({ name, pick }) => {
    const look = pick(shape(report));
    const { tone, label } = alive || look.tone === "none" ? look : UNKNOWN;
    return `<div class="row"><span class="name">${name}</span><b>${esc(look.version)}</b><span class="lamp ${tone}">${esc(label)}</span></div><div class="track">${bars(found, pick).map((b) => bar(b, name)).join("")}</div>`;
  }).join("");
  const links = Object.entries(RANGES)
    .map(([key, r]) => `<a href="?range=${key}"${key === range ? ' aria-current="true"' : ""}>${r.label}</a>`)
    .join("");
  return `<section><div class="head"><h2>プロセス</h2><nav>${links}</nav></div><div class="timeline"><div class="ticks">${ticks(from, now, RANGES[range])}</div>${rows}<p class="hint">帯を選ぶと、期間とバージョンが出ます。</p></div></section>`;
}
