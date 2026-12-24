import { esc, time } from "./format.js";
import { graph, GRAPH_STYLE } from "./graph.js";

const QUIET_AFTER = 3 * 60 * 1000;

function ago(ms) {
  const minutes = Math.floor(ms / 60000);
  if (minutes < 1) return "1 分以内";
  if (minutes < 60) return `${minutes} 分前`;
  if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} 時間前`;
  return `${Math.floor(minutes / 1440)} 日前`;
}

const STATES = {
  up: { tone: "good", label: "動作中", note: "応答しています" },
  silent: { tone: "warn", label: "応答なし", note: "停止かどうかを確認中です" },
  down: { tone: "bad", label: "停止中", note: "再起動の結果は DM に届きます" },
};

function life(entry, now) {
  if (now - entry.receivedAt <= QUIET_AFTER) return STATES[entry.report.state];
  return {
    tone: "quiet",
    label: "状態不明",
    note: `報告がありません（最後は${STATES[entry.report.state].label}）`,
  };
}

function row(name, value) {
  return `<div><dt>${esc(name)}</dt><dd>${esc(value)}</dd></div>`;
}

function counts(h) {
  return `<section><h2>件数</h2><dl class="counts">${row("作業中", h.running)}${row("待っている依頼", h.waiting)}${row("答え待ち", h.unanswered)}</dl></section>`;
}

function errors(list) {
  if (list.length === 0) return "<ul><li>ありません</li></ul>";
  return `<ul>${list
    .toReversed()
    .map((e) => `<li><time>${esc(time(e.at))}</time> ${esc(e.kind)}</li>`)
    .join("")}</ul>`;
}

const STYLE = `
:root{color-scheme:light dark;--bg:#f6f7f8;--card:#fff;--text:#1b1f23;--sub:#5b6570;--line:#e1e5e9;--good:#187741;--warn:#8a5a00;--bad:#b3261e;--quiet:#5b6570;--info:#1f5fbf}
@media(prefers-color-scheme:dark){:root{--bg:#14171a;--card:#1e2226;--text:#eceff1;--sub:#a3adb7;--line:#30363c;--good:#5fcf8c;--warn:#f0b849;--bad:#ff8a80;--quiet:#a3adb7;--info:#8ab4ff}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:16px/1.6 system-ui,sans-serif}
header{max-width:32rem;margin:0 auto;padding:1rem 1rem 0;display:flex;justify-content:space-between;align-items:baseline;gap:1rem;font-size:.8rem}
main{max-width:32rem;margin:0 auto;padding:.75rem 1rem 1rem;display:grid;gap:.75rem}
section{background:var(--card);border:1px solid var(--line);border-radius:.75rem;padding:1rem}
h1{font-size:1rem;margin:0}h2{font-size:.875rem;color:var(--sub);margin:0 0 .5rem}
p{margin:.25rem 0 0}.state{font-size:2rem;font-weight:700;line-height:1.3;transition:color .9s ease-in-out}
.good{color:var(--good)}.warn{color:var(--warn)}.bad{color:var(--bad)}.quiet{color:var(--quiet)}.info{color:var(--info)}
dl{margin:0}dl div{display:flex;justify-content:space-between;gap:1rem;padding:.25rem 0}
dt,time{color:var(--sub)}dt{flex:none}dd{margin:0;text-align:right;overflow-wrap:anywhere}
.counts{display:grid;grid-template-columns:repeat(3,1fr);gap:.5rem;text-align:center}
.counts div{display:flex;flex-direction:column-reverse;padding:0;gap:0}.counts dt{font-size:.8rem}.counts dd{text-align:center;font-size:1.75rem;font-weight:700}
ul{list-style:none;margin:0;padding:0}li{padding:.25rem 0;overflow-wrap:anywhere}
.errors{height:7.35rem;overflow-y:auto}${GRAPH_STYLE}`;

function body(entry, now) {
  if (!entry) return "<section><p>見張りからの報告は、まだ届いていません。</p></section>";
  const s = life(entry, now);
  const { report, receivedAt } = entry;
  const { health } = report;
  return `<section><div class="state ${s.tone}">${esc(s.label)}</div><p>${esc(s.note)}</p>
<dl>${row("最後の報告", `${time(receivedAt)}（${ago(now - receivedAt)}）`)}${row("最後の応答", time(report.lastAlive))}</dl></section>
${health ? counts(health) : "<section><p>バージョンと件数は、まだ届いていません。</p></section>"}
<section><h2>最近のエラー</h2><div class="errors" tabindex="0" role="region" aria-label="最近のエラー">${errors(report.errors)}</div></section>
${health ? `<section><h2>プロセス</h2>${graph(health, report.state, s.tone !== "quiet")}</section>` : ""}`;
}

export function page(entry, now) {
  return `<!doctype html>
<html lang="ja"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><noscript><meta http-equiv="refresh" content="60"></noscript><script type="module" src="/live.js"></script><title>assie の様子</title><style>${STYLE}</style></head>
<body><header><h1>assie の様子</h1><span id="stale" class="bad" hidden>画面を更新できていません</span></header><main>${body(entry, now)}</main></body></html>`;
}
