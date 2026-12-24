import { esc, time } from "./format.js";

const RADIUS = 28;
const MIDDLE = 92;
const COLUMNS = { watch: 44, parent: 152, worker: 266 };
const EYE = '<path class="eye" d="M-13 0Q0 -14 13 0Q0 14 -13 0Z"/><circle class="pupil" r="4"/>';

const UP = { tone: "good", label: "動作中", flows: true };
const UNKNOWN = { tone: "quiet", label: "不明" };
const STATES = {
  up: UP,
  silent: { tone: "warn", label: "応答なし" },
  down: { tone: "bad", label: "停止中" },
};
const DEPLOYS = {
  preparing: { tone: "warn", label: "起動中", flows: true },
  waiting: { tone: "info", label: "切り替え待ち", flows: true },
  failed: { tone: "bad", label: "デプロイ失敗" },
};

const short = (v) => (v.length > 9 ? `${v.slice(0, 8)}…` : v);

function node({ key, x, y, name, version, look, note = "" }) {
  const inside = version === undefined ? EYE : `<text class="version" y="4">${esc(short(version))}</text>`;
  return `<g data-key="${key}" data-version="${esc(version ?? "")}" class="node ${look.tone}${look.flows ? " live" : ""}" transform="translate(${x} ${y}) scale(1)"><title>${esc([name, version, look.label, note].filter(Boolean).join(" "))}</title><circle class="halo" r="${RADIUS}"/><circle class="ring" r="${RADIUS}"/>${inside}<text class="name" y="43">${esc(name)}</text><text class="label" y="57">${esc(look.label)}</text><text class="note" y="70">${esc(note)}</text></g>`;
}

function edge(a, b, look) {
  const from = a.x + RADIUS + 3;
  const to = b.x - RADIUS - 5;
  const bend = (from + to) / 2;
  const path = `M${from} ${a.y}C${bend} ${a.y} ${bend} ${b.y} ${to} ${b.y}`;
  return `<g data-key="${b.key}" class="edge ${look.tone}${look.flows ? " live" : ""}"><path class="line" d="${path}"/><path class="flow" d="${path}"/><path class="tip" d="M${to - 5} ${b.y - 5}L${to + 1} ${b.y}L${to - 5} ${b.y + 5}"/></g>`;
}

export function graph(health, state, reported) {
  const { deploy } = health;
  const daemon = reported ? STATES[state] : UNKNOWN;
  const alive = reported && state === "up";
  const watch = { key: "watch", x: COLUMNS.watch, y: MIDDLE, name: "見張り", look: reported ? UP : { ...UNKNOWN, label: "報告なし" } };
  const parent = { key: "parent", x: COLUMNS.parent, y: MIDDLE, name: "親プロセス", version: health.supervisorVersion || "不明", look: alive ? UP : UNKNOWN };
  const workers = [
    { key: "worker", x: COLUMNS.worker, y: deploy ? 34 : MIDDLE, name: deploy ? "旧ワーカー" : "ワーカー", version: health.version || "不明", look: daemon, note: `${time(health.startedAt)} 起動` },
  ];
  if (deploy) {
    const known = alive || deploy.state === "failed";
    const look = known ? (DEPLOYS[deploy.state] ?? { tone: "quiet", label: deploy.state }) : UNKNOWN;
    workers.push({ key: "next", x: COLUMNS.worker, y: 150, name: "新ワーカー", version: deploy.version || "—", look, note: time(deploy.at) });
  }
  const edges = [edge(watch, parent, daemon), ...workers.map((w) => edge(parent, w, w.look))];
  return `<svg class="graph" viewBox="0 0 320 228" role="group" aria-label="プロセスのつながり"><defs><pattern id="dots" width="16" height="16" patternUnits="userSpaceOnUse"><circle cx="8" cy="8" r=".8"/></pattern></defs><rect class="canvas" width="320" height="228" rx="8"/><rect width="320" height="228" rx="8" fill="url(#dots)"/><g data-keyed>${edges.join("")}</g><g data-keyed>${[watch, parent, ...workers].map(node).join("")}</g></svg>`;
}

export const GRAPH_STYLE = `
.node,.edge{transition:color .9s ease-in-out}
.graph{display:block;width:100%;height:auto;font-size:11px;text-anchor:middle}
.canvas{fill:var(--bg)}#dots circle{fill:var(--line)}
.ring{fill:var(--card);stroke:currentColor;stroke-width:3}.halo{fill:currentColor;opacity:.12;transform:scale(1.2)}
.node .version{fill:var(--text);font-size:12px;font-weight:700}.node .name{fill:var(--text);font-weight:600}.node .label{fill:currentColor;font-weight:600}.node .note{fill:var(--sub);font-size:9.5px}
.eye{fill:none;stroke:currentColor;stroke-width:2;stroke-linejoin:round}.pupil{fill:currentColor}
.node.quiet .ring,.node.bad .ring{stroke-dasharray:5 4}
.edge path{fill:none;stroke:currentColor;stroke-width:2;stroke-linecap:round;stroke-linejoin:round}
.edge .line{opacity:.35}.edge:not(.live) .line{stroke-dasharray:2 6;opacity:.8}.edge .flow{display:none}
.edge.live .flow{display:inline;stroke-width:4;stroke-dasharray:.1 17.9;animation:flow 1.1s linear infinite}
.node.live .halo{animation:pulse 2.4s ease-in-out infinite}
@keyframes flow{from{stroke-dashoffset:18}to{stroke-dashoffset:0}}
@keyframes pulse{50%{transform:scale(1.05);opacity:.3}}
@media(prefers-reduced-motion:reduce){.edge.live .flow,.node.live .halo{animation:none}}`;
