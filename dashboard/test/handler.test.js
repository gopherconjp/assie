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
  for (const want of ["動作中", "v0.8.0", "v0.7.4", "切り替え待ち", "12/24 19:12 起動", "<time>12/24 20:00</time>", "<dd>1</dd>", "<dd>2</dd>", "<dd>3</dd>", "12/24 18:30", "reflect"]) {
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

test("親プロセスと新旧のワーカーが、それぞれ立っているかを出す", async () => {
  const lamps = async (deploy, state = "up", later = 0) => {
    const html = await shown({ ...REPORT, state, health: { ...REPORT.health, deploy } }, later);
    return [...html.matchAll(/<div class="(?:parent|worker) [^"]*"><span class="name">(.*?)<\/span><b>(.*?)<\/b><span class="lamp">(.*?)<\/span>/g)].map((m) => m.slice(1).join(" "));
  };
  const at = REPORT.last_alive;
  const waiting = { state: "waiting", version: "v0.9.0", at };
  assert.deepEqual(await lamps(undefined), ["親プロセス v0.7.4 動作中", "ワーカー v0.8.0 動作中"]);
  assert.deepEqual(await lamps({ state: "preparing", at }), ["親プロセス v0.7.4 動作中", "旧ワーカー v0.8.0 動作中", "新ワーカー — 起動中"]);
  assert.deepEqual(await lamps(waiting), ["親プロセス v0.7.4 動作中", "旧ワーカー v0.8.0 動作中", "新ワーカー v0.9.0 切り替え待ち"]);
  assert.deepEqual(await lamps({ ...waiting, state: "failed" }), ["親プロセス v0.7.4 動作中", "旧ワーカー v0.8.0 動作中", "新ワーカー v0.9.0 デプロイ失敗"]);
  const unknown = ["親プロセス v0.7.4 不明", "旧ワーカー v0.8.0 不明", "新ワーカー v0.9.0 不明"];
  assert.deepEqual(await lamps(waiting, "silent"), unknown);
  assert.deepEqual(await lamps(waiting, "down"), unknown);
  assert.deepEqual(await lamps(waiting, "up", 3 * 60000 + 1), unknown);
});

test("状態、件数、エラー、プロセスの順に並べる", async () => {
  const html = await shown(REPORT);
  const at = ['class="state', "<h2>件数", "<h2>最近のエラー", "<h2>プロセス"].map((v) => html.indexOf(v));
  assert.ok(at[0] > 0);
  assert.deepEqual(at, at.toSorted((a, b) => a - b));
});

test("エラーは新しい順に出し、3 行に入らない分を折りたたむ", async () => {
  const listed = async (n) => {
    const errors = Array.from({ length: n }, (_, i) => ({ at: REPORT.last_alive, kind: `e${i + 1}` }));
    const [open, folded = ""] = (await shown({ ...REPORT, errors })).split("<details>");
    const kinds = (html) => [...html.matchAll(/<\/time> (e\d+)<\/li>/g)].map((m) => m[1]).join(" ");
    return [kinds(open), folded.match(/<summary>(.*?)<\/summary>/)?.[1], kinds(folded)];
  };
  assert.deepEqual(await listed(3), ["e3 e2 e1", undefined, ""]);
  assert.deepEqual(await listed(5), ["e5 e4", "ほか 3 件", "e3 e2 e1"]);
});
