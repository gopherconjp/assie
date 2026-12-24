const QUIET_AFTER = 3 * 60 * 1000;

const ESCAPES = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
const esc = (v) => String(v).replace(/[&<>"']/g, (c) => ESCAPES[c]);

const clock = new Intl.DateTimeFormat("ja-JP", {
  timeZone: "Asia/Tokyo",
  month: "numeric",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
});

function time(v) {
  const d = new Date(v);
  return v && !Number.isNaN(d.getTime()) ? clock.format(d) : "不明";
}

function ago(ms) {
  const minutes = Math.floor(ms / 60000);
  if (minutes < 1) return "1 分以内";
  if (minutes < 60) return `${minutes} 分前`;
  if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} 時間前`;
  return `${Math.floor(minutes / 1440)} 日前`;
}

const DEPLOYS = { preparing: "準備中", waiting: "待機中", failed: "失敗" };
const NEXT = { preparing: ["warn", "起動中"], waiting: ["good", "切り替え待ち"], failed: ["bad off", "停止"] };

const STATES = {
  up: { tone: "good", label: "動作中", note: "" },
  silent: { tone: "warn", label: "応答なし", note: "停止かどうかを確かめています。" },
  down: { tone: "bad", label: "停止中", note: "見張りが再起動を試しました。結果は DM に届きます。" },
};

function life(entry, now) {
  if (now - entry.receivedAt <= QUIET_AFTER) return STATES[entry.report.state];
  return {
    tone: "quiet",
    label: "状態不明",
    note: `見張りからの報告が途切れています。Mac のスリープか電源断、または見張りの停止です。最後の報告では「${STATES[entry.report.state].label}」でした。`,
  };
}

function row(name, value) {
  return `<div><dt>${esc(name)}</dt><dd>${esc(value)}</dd></div>`;
}

function worker(name, version, tone, label) {
  return `<div class="worker ${tone}"><span>${esc(name)}</span><b>${esc(version)}</b><span class="lamp">${esc(label)}</span></div>`;
}

function workers(h, alive) {
  const now = alive ? ["good", "動作中"] : ["quiet", "不明"];
  const version = h.version || "不明";
  if (!h.deploy) return `<div class="workers">${worker("ワーカー", version, ...now)}</div>`;
  const next = alive || h.deploy.state === "failed" ? (NEXT[h.deploy.state] ?? ["quiet", h.deploy.state]) : ["quiet", "不明"];
  return `<div class="workers">${worker("旧ワーカー", version, ...now)}<span class="arrow">→</span>${worker("新ワーカー", h.deploy.version || "—", ...next)}</div>`;
}

function details(h, alive) {
  if (!h) return "<section><p>バージョンと件数は、まだ届いていません。</p></section>";
  const deploy = h.deploy ? `${DEPLOYS[h.deploy.state] ?? h.deploy.state}（${time(h.deploy.at)}）` : "なし";
  return `<section><h2>プロセス</h2>${workers(h, alive)}<dl>${row("デプロイ", deploy)}${row("起動", time(h.startedAt))}${row("親プロセス", h.supervisorVersion || "不明")}</dl></section>
<section><h2>件数</h2><dl class="counts">${row("作業中", h.running)}${row("待っている依頼", h.waiting)}${row("答え待ち", h.unanswered)}</dl></section>`;
}

function errors(list) {
  if (list.length === 0) return "<p>ありません。</p>";
  return `<ul>${list
    .toReversed()
    .map((e) => `<li><time>${esc(time(e.at))}</time> ${esc(e.kind)}</li>`)
    .join("")}</ul>`;
}

const STYLE = `
:root{color-scheme:light dark;--bg:#f6f7f8;--card:#fff;--text:#1b1f23;--sub:#5b6570;--line:#e1e5e9;--good:#187741;--warn:#8a5a00;--bad:#b3261e;--quiet:#5b6570}
@media(prefers-color-scheme:dark){:root{--bg:#14171a;--card:#1e2226;--text:#eceff1;--sub:#a3adb7;--line:#30363c;--good:#5fcf8c;--warn:#f0b849;--bad:#ff8a80;--quiet:#a3adb7}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:16px/1.6 system-ui,sans-serif}
main{max-width:32rem;margin:0 auto;padding:1rem;display:grid;gap:.75rem}
section{background:var(--card);border:1px solid var(--line);border-radius:.75rem;padding:1rem}
h1{font-size:1rem;margin:0}h2{font-size:.875rem;color:var(--sub);margin:0 0 .5rem}
p{margin:.25rem 0 0}.state{font-size:2rem;font-weight:700;line-height:1.3}
.good{color:var(--good)}.warn{color:var(--warn)}.bad{color:var(--bad)}.quiet{color:var(--quiet)}
dl{margin:0}dl div{display:flex;justify-content:space-between;gap:1rem;padding:.25rem 0}
dt,time{color:var(--sub)}dt{flex:none}dd{margin:0;text-align:right;overflow-wrap:anywhere}
.counts{display:grid;grid-template-columns:repeat(3,1fr);gap:.5rem;text-align:center}
.counts div{display:flex;flex-direction:column-reverse;padding:0;gap:0}.counts dt{font-size:.8rem}.counts dd{text-align:center;font-size:1.75rem;font-weight:700}
.workers{display:flex;align-items:center;gap:.5rem;margin-bottom:.5rem}.arrow{color:var(--sub)}
.worker{flex:1;min-width:0;display:grid;padding:.5rem .75rem;border:2px solid;border-radius:.5rem;font-size:.8rem}
.worker b{color:var(--text);font-size:1.1rem;overflow-wrap:anywhere}.worker>:first-child{color:var(--sub)}.off{border-style:dashed}
.lamp::before{content:"";display:inline-block;width:.6rem;height:.6rem;margin-right:.35rem;border:2px solid;border-radius:50%}.good .lamp::before,.warn .lamp::before{background:currentColor}
ul{list-style:none;margin:0;padding:0}li{padding:.25rem 0;overflow-wrap:anywhere}`;

function body(entry, now) {
  if (!entry) return "<section><p>見張りからの報告は、まだ届いていません。</p></section>";
  const s = life(entry, now);
  const { report, receivedAt } = entry;
  return `<section><div class="state ${s.tone}">${esc(s.label)}</div>${s.note ? `<p>${esc(s.note)}</p>` : ""}
<dl>${row("最後の報告", `${time(receivedAt)}（${ago(now - receivedAt)}）`)}${row("最後の応答", time(report.lastAlive))}</dl></section>
${details(report.health, s.tone === "good")}
<section><h2>最近のエラー</h2>${errors(report.errors)}</section>`;
}

export function page(entry, now) {
  return `<!doctype html>
<html lang="ja"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="60"><title>assie の様子</title><style>${STYLE}</style></head>
<body><main><h1>assie の様子</h1>${body(entry, now)}</main></body></html>`;
}
