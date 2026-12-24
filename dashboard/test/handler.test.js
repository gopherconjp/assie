import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { handle } from "../src/handler.js";

const NOW = Date.parse("2026-12-24T12:00:00Z");
const ACCESS = { aud: "app" };

const REPORT = JSON.parse(readFileSync(new URL("report.json", import.meta.url), "utf8"));

function memory() {
  let kept;
  return { put: async (v) => void (kept = v), get: async () => kept };
}

function post(body, type = "application/json") {
  return new Request("https://x.test/", { method: "POST", body, headers: { "Content-Type": type } });
}

const get = () => new Request("https://x.test/");

async function shown(report, later = 0) {
  const latest = memory();
  assert.equal((await handle(post(JSON.stringify(report)), latest, ACCESS, NOW)).status, 204);
  return (await handle(get(), latest, ACCESS, NOW + later)).text();
}

test("Access を通らない要求は、読みも書きも断る", async () => {
  const latest = memory();
  assert.equal((await handle(get(), latest, undefined, NOW)).status, 403);
  assert.equal((await handle(post(JSON.stringify(REPORT)), latest, undefined, NOW)).status, 403);
  assert.equal(await latest.get(), undefined);
});

test("送られた状態を出す", async () => {
  const html = await shown(REPORT);
  for (const want of ["動作中", "v0.8.0", "v0.7.4", "切り替え待ち", "12/24 19:12 起動", "切り替え待ち 12/24 20:00", "<dd>1</dd>", "<dd>2</dd>", "<dd>3</dd>", "12/24 18:30", "reflect"]) {
    assert.ok(html.includes(want), want);
  }
});

test("報告が途切れたら、動作中とは出さない", async () => {
  assert.ok((await shown(REPORT, 3 * 60000)).includes('state good">動作中'));
  const html = await shown(REPORT, 3 * 60000 + 1);
  assert.ok(html.includes('state quiet">状態不明'));
  assert.ok(html.includes("報告がありません（最後は動作中）"));
  assert.ok(html.includes("3 分前"));
});

test("停止と応答なしを出し分け、バージョンと件数がなくても出す", async () => {
  assert.ok((await shown({ state: "down" })).includes("停止中"));
  assert.ok((await shown({ state: "silent" })).includes("応答なし"));
});

test("知らない項目は残さず、文字はそのまま HTML にしない", async () => {
  const latest = memory();
  const sent = { ...REPORT, message: "依頼の本文", errors: [{ at: "x", kind: "<script>" }] };
  await handle(post(JSON.stringify(sent)), latest, ACCESS, NOW);
  assert.ok(!JSON.stringify(await latest.get()).includes("依頼の本文"));
  const html = await (await handle(get(), latest, ACCESS, NOW)).text();
  assert.ok(html.includes("&lt;script&gt;") && !html.includes("<script>"));
});

test("読めない要求は断り、前の状態を残す", async () => {
  const latest = memory();
  await handle(post(JSON.stringify(REPORT)), latest, ACCESS, NOW);
  const before = await latest.get();
  for (const [request, status] of [
    [post("{"), 400],
    [post("null"), 400],
    [post('{"state":"other"}'), 400],
    [post(JSON.stringify(REPORT), "text/plain"), 415],
    [post(`"${"x".repeat(40000)}"`), 413],
    [new Request("https://x.test/", { method: "DELETE" }), 405],
    [new Request("https://x.test/other"), 404],
  ]) {
    assert.equal((await handle(request, latest, ACCESS, NOW)).status, status);
  }
  assert.equal(await latest.get(), before);
});

test("報告がまだなければ、そう出す", async () => {
  assert.ok((await (await handle(get(), memory(), ACCESS, NOW)).text()).includes("まだ届いていません"));
});

test("プロセスのつながりと、それぞれの状態を出す", async () => {
  const nodes = async (deploy, state = "up", later = 0) => {
    const html = await shown({ ...REPORT, state, health: { ...REPORT.health, deploy } }, later);
    const edges = [...html.matchAll(/<g [^>]*class="edge (.*?)">/g)].map((m) => m[1]).join(" / ");
    return [...[...html.matchAll(/<title>(?!assie)(.*?)<\/title>/g)].map((m) => m[1]), edges];
  };
  const at = "2026-12-24T20:00:00+09:00";
  const waiting = { state: "waiting", version: "v0.9.0", at };
  const up = ["見張り 動作中", "親プロセス v0.7.4 動作中"];
  const old = "旧ワーカー v0.8.0 動作中 12/24 19:12 起動";
  assert.deepEqual(await nodes(undefined), [...up, "ワーカー v0.8.0 動作中 12/24 19:12 起動", "good live / good live"]);
  assert.deepEqual(await nodes({ state: "preparing", at }), [...up, old, "新ワーカー — 起動中 12/24 20:00", "good live / good live / warn live"]);
  assert.deepEqual(await nodes(waiting), [...up, old, "新ワーカー v0.9.0 切り替え待ち 12/24 20:00", "good live / good live / info live"]);
  assert.deepEqual(await nodes({ ...waiting, state: "failed" }), [...up, old, "新ワーカー v0.9.0 デプロイ失敗 12/24 20:00", "good live / good live / bad"]);
  const lost = (watch, worker) => [watch, "親プロセス v0.7.4 不明", `旧ワーカー v0.8.0 ${worker} 12/24 19:12 起動`, "新ワーカー v0.9.0 不明 12/24 20:00"];
  assert.deepEqual(await nodes(waiting, "silent"), [...lost("見張り 動作中", "応答なし"), "warn / warn / quiet"]);
  assert.deepEqual(await nodes(waiting, "down"), [...lost("見張り 動作中", "停止中"), "bad / bad / quiet"]);
  assert.deepEqual(await nodes(waiting, "up", 3 * 60000 + 1), [...lost("見張り 報告なし", "不明"), "quiet / quiet / quiet"]);
});

test("エラーは新しい順に、すべて出す", async () => {
  const errors = Array.from({ length: 20 }, (_, i) => ({ at: REPORT.last_alive, kind: `e${i + 1}` }));
  const kinds = [...(await shown({ ...REPORT, errors })).matchAll(/<\/time> e(\d+)<\/li>/g)].map((m) => Number(m[1]));
  assert.deepEqual(kinds, Array.from({ length: 20 }, (_, i) => 20 - i));
});
