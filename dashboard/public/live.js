const EVERY = 60 * 1000;
const LASTS = 900;
const MOVES = ["transform", "d"];
const NUMBER = /-?\d+(?:\.\d+)?/g;

const running = new WeakMap();

export function between(from, to, t) {
  const start = from.match(NUMBER).map(Number);
  let i = 0;
  return to.replace(NUMBER, (v) => {
    const a = start[i++] ?? Number(v);
    return String(Math.round((a + (Number(v) - a) * t) * 100) / 100);
  });
}

export function gather(d, [x, y], [endX, endY]) {
  let i = 0;
  return d.replace(NUMBER, (v) => (i++ % 2 === 0 ? Number(v) - endX + x : Number(v) - endY + y));
}

export function promoted(before, after) {
  return Boolean(before.next && !after.next && before.next === after.worker);
}

const calm = () => matchMedia("(prefers-reduced-motion: reduce)").matches;
const ease = (t) => (t < 0.5 ? 4 * t ** 3 : 1 - (2 - 2 * t) ** 3 / 2);

function glide(el, name, to) {
  const moves = running.get(el) ?? {};
  running.set(el, moves);
  if ((moves[name]?.to ?? el.getAttribute(name)) === to) return;
  const move = { to };
  moves[name] = move;
  const from = el.getAttribute(name);
  if (calm()) {
    el.setAttribute(name, to);
    return;
  }
  let began;
  const step = (now) => {
    if (moves[name] !== move) return;
    began ??= now;
    const t = Math.min(1, (now - began) / LASTS);
    el.setAttribute(name, t === 1 ? to : between(from, to, ease(t)));
    if (t < 1) requestAnimationFrame(step);
  };
  requestAnimationFrame(step);
}

function fade(el, from, to) {
  return el.animate([{ opacity: from }, { opacity: to }], { duration: calm() ? 0 : LASTS, easing: "ease-in-out", fill: to ? "none" : "forwards" });
}

function morph(old, fresh) {
  if (old.nodeType !== Node.ELEMENT_NODE) {
    if (old.data === fresh.data) return;
    old.data = fresh.data;
    if (old.parentNode.localName === "text") fade(old.parentNode, 0, 1);
    return;
  }
  for (const { name } of [...old.attributes]) if (!fresh.hasAttribute(name)) old.removeAttribute(name);
  for (const { name, value } of fresh.attributes) {
    if (MOVES.includes(name) && old.hasAttribute(name)) glide(old, name, value);
    else if (old.getAttribute(name) !== value) old.setAttribute(name, value);
  }
  if (old.dataset.keyed !== undefined) return keyed(old, fresh);
  const [a, b] = [[...old.childNodes], [...fresh.childNodes]];
  if (a.length === b.length && a.every((n, i) => n.nodeName === b[i].nodeName)) a.forEach((n, i) => morph(n, b[i]));
  else old.replaceChildren(...b);
}

const points = (d) => d.match(NUMBER).map(Number);

function enter(el, group) {
  group.prepend(el);
  fade(el, 0, 1);
  if (calm()) return;
  const parent = group.ownerSVGElement.querySelector('.node[data-key="parent"]');
  if (el.classList.contains("node")) {
    const to = el.getAttribute("transform");
    el.setAttribute("transform", parent.getAttribute("transform").replace(/scale\(.*?\)/, "scale(0.2)"));
    glide(el, "transform", to);
    return;
  }
  const line = points(el.querySelector(".line").getAttribute("d"));
  for (const path of el.querySelectorAll("path")) {
    const to = path.getAttribute("d");
    path.setAttribute("d", path.classList.contains("tip") ? gather(to, line.slice(0, 2), line.slice(-2)) : to.replace(NUMBER, ((i) => () => line[i++ % 2])(0)));
    glide(path, "d", to);
  }
}

function leave(el) {
  delete el.dataset.key;
  const place = el.getAttribute("transform");
  if (place) glide(el, "transform", place.replace(/scale\(.*?\)/, "scale(0.2)"));
  fade(el, 1, 0).finished.then(() => el.remove());
}

const members = (group) => new Map([...group.children].filter((el) => el.dataset.key).map((el) => [el.dataset.key, el]));

function keyed(group, fresh) {
  const now = members(group);
  const wanted = members(fresh);
  for (const [key, el] of now) if (!wanted.has(key)) leave(el);
  for (const [key, el] of wanted) {
    if (now.has(key)) morph(now.get(key), el);
    else enter(el, group);
  }
}

function versions(doc) {
  return Object.fromEntries([...doc.querySelectorAll(".node[data-version]")].map((el) => [el.dataset.key, el.dataset.version]));
}

function promote() {
  for (const el of document.querySelectorAll('[data-key="worker"]')) leave(el);
  for (const el of document.querySelectorAll('[data-key="next"]')) el.dataset.key = "worker";
}

export function apply(fresh) {
  if (promoted(versions(document), versions(fresh))) promote();
  morph(document.querySelector("main"), fresh.querySelector("main"));
}

async function refresh() {
  const stale = document.getElementById("stale");
  try {
    const res = await fetch(location.href, { redirect: "manual", signal: AbortSignal.timeout(EVERY / 2) });
    if (res.type === "opaqueredirect" || res.status === 401 || res.status === 403) return location.reload();
    if (!res.ok) throw new Error(res.statusText);
    const fresh = new DOMParser().parseFromString(await res.text(), "text/html");
    if (fresh.querySelector("style").textContent !== document.querySelector("style").textContent) return location.reload();
    apply(fresh);
    stale.hidden = true;
  } catch {
    stale.hidden = false;
  }
}

function start() {
  setInterval(() => document.hidden || refresh(), EVERY);
  document.addEventListener("visibilitychange", () => document.hidden || refresh());
}

if (typeof document !== "undefined") start();
