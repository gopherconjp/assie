import assert from "node:assert/strict";
import { test } from "node:test";
import { between, gather, promoted } from "../public/live.js";

test("位置の数字だけを、始まりから終わりへ動かす", () => {
  const [from, to] = ["translate(152 92) scale(0.2)", "translate(266 150) scale(1)"];
  assert.equal(between(from, to, 0), from);
  assert.equal(between(from, to, 0.5), "translate(209 121) scale(0.6)");
  assert.equal(between(from, to, 1), to);
});

test("矢じりは形を保ったまま、線の始まりに寄せる", () => {
  assert.equal(gather("M228 145L234 150L228 155", [183, 92], [233, 150]), "M178 87L184 92L178 97");
});

test("新ワーカーがワーカーになったときだけ、引き継いだとみなす", () => {
  const during = { worker: "v0.8.0", next: "v0.9.0" };
  assert.equal(promoted(during, { worker: "v0.9.0" }), true);
  assert.equal(promoted(during, { worker: "v0.8.0" }), false);
  assert.equal(promoted(during, during), false);
  assert.equal(promoted({ worker: "v0.8.0" }, { worker: "v0.9.0" }), false);
});
