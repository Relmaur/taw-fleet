// How the Herdr Integration refreshes, run on a fake clock against fake
// taw-fleet answers (TestModRefresh copies main.js beside this file).
import assert from "node:assert/strict";
let now = 1e12;
Date.now = () => now;
const G = globalThis.G = { watch: {}, calls: [], exec: null, noFolder: null };
const { default: View } = await import("./main.mjs");

const flush = async () => { for (let i = 0; i < 60; i++) await new Promise((r) => setImmediate(r)); };
const ok = (o) => ({ code: 0, stdout: JSON.stringify({ schema: 1, ...o }), stderr: "" });
const bad = (why) => ({ code: 1, stdout: "", stderr: `taw-fleet: ${why}\n` });
const CACHES = "/home/Library/Caches/taw-fleet";
const what = (args) => ["fleets", "list", "doctor", "live", "comments", "prs"].find((c) => args.includes(c));
const site = { slug: "acme", name: "Acme", status: "halted", themes: [] };
const good = {
  fleets: ok({ fleets: [{ name: "Personal", default: true, current: true, args: [] }] }),
  list: ok({ fleet: "Personal", sites: [site] }),
  doctor: ok({ findings: [{ site: "acme", id: "x" }] }),
  live: ok({ production: { acme: { reachable: true } } }),
  comments: ok({ comments: { acme: { open: 2 } } }),
  prs: ok({ themes: [{ site: "acme", theme: "t", github: { repo: "a/t" } }] }),
};
const answers = (over = {}) => async (args) => ({ ...good, ...over })[what(args)];

async function open(exec) {
  Object.assign(G, { watch: {}, calls: [], noFolder: G.noFolder });
  const set = (f) => { G.exec = (args) => { G.calls.push(args.join(" ")); return f(args); }; };
  set(exec);
  const timers = [];
  const cx = {
    notify() {}, focus_handle: () => ({ focus() {} }), spawn: (f) => { f(cx); }, sleep: async () => {},
    timer: { every: (ms, f) => timers.push({ ms, at: now + ms, f, again: true }), after: (ms, f) => timers.push({ ms, at: now + ms, f }) },
  };
  const v = new View();
  v.alerts = () => {};
  v.init({}, cx);
  await flush();
  return {
    v, cx, set,
    load: async (fresh) => { v.load(cx, fresh); await flush(); },
    touch: async (dir) => { G.watch[dir](["file"]); await flush(); },
    pass: async (ms) => {
      const end = now + ms;
      for (;;) {
        const next = timers.filter((t) => t.at <= end).sort((a, b) => a.at - b.at)[0];
        if (!next) break;
        now = next.at;
        if (next.again) next.at += next.ms; else timers.splice(timers.indexOf(next), 1);
        next.f(cx);
        await flush();
      }
      now = end;
    },
    drawn: () => v.render(cx).texts.join("\n"),
    lists: () => G.calls.filter((c) => c.includes("list")).length,
  };
}

const tests = {
  async "a good load says updated"() {
    const { v, drawn } = await open(answers());
    assert.equal(v.failed, null);
    assert.match(drawn(), /Updated just now/);
  },
  async "a service that fails keeps its last answer and says so"() {
    const { v, set, load, drawn } = await open(answers());
    set(answers({ live: bad("timeout"), comments: bad("timeout"), prs: bad("timeout"), doctor: bad("timeout") }));
    await load(true);
    const f = v.fleets[0];
    assert.equal(f.live.acme.reachable, true);
    assert.equal(f.feedback.acme.open, 2);
    assert.equal(f.prs["acme/t"].repo, "a/t");
    assert.equal(f.findings.acme.length, 1);
    assert.match(drawn(), /Not refreshed: findings, production, BugSmash, GitHub/);
    assert.doesNotMatch(drawn(), /Updated just now/);
  },
  async "saved answers don't hide a failed ask, a later one clears it"() {
    const { v, set, load, pass } = await open(answers());
    set(answers({ comments: bad("timeout") }));
    await load(true);
    set(answers());
    await load(false);
    assert.ok(v.failed, "a quiet load right after must not clear it");
    await pass(5 * 60 * 1000 + 1000);
    assert.equal(v.failed, null);
    set(answers({ comments: bad("timeout") }));
    await load(true);
    set(answers());
    await load(true);
    assert.equal(v.failed, null);
  },
  async "every site failing is the service failing, one isn't"() {
    const { v, set, load } = await open(answers());
    set(answers({ comments: ok({ comments: { acme: { error: "offline" } } }), live: ok({ production: { acme: { reachable: false }, b: { reachable: true } } }) }));
    await load(true);
    assert.equal(v.failed.text, "Not refreshed: BugSmash");
    assert.equal(v.fleets[0].live.acme.reachable, false, "a site that is down shows as down");
  },
  async "a service that isn't set up is no failure"() {
    for (const [live, comments] of G.notSetUp) {
      const { v } = await open(answers({ live: bad(live), comments: bad(comments) }));
      assert.equal(v.failed, null, `${live} / ${comments}`);
    }
  },
  async "pull requests that failed are asked again by the next load"() {
    const { v, set, load } = await open(answers({ prs: bad("timeout") }));
    set(answers());
    await load(false);
    assert.equal(v.fleets[0].prs["acme/t"].repo, "a/t");
  },
  async "a site list that fails keeps the sites"() {
    const { v, set, load, drawn } = await open(answers());
    set(answers({ list: bad("boom") }));
    await load(false);
    assert.equal(v.fleets[0].sites.length, 1);
    assert.equal(v.fleets[0].error, "boom");
    assert.match(drawn(), /Not refreshed: Personal's sites/);
    set(answers());
    await load(false);
    assert.equal(v.fleets[0].error, undefined);
  },
  async "a cache change reloads once"() {
    const { touch, pass, lists } = await open(answers());
    const n = lists();
    await touch(`${CACHES}/live`);
    await touch(`${CACHES}/live`);
    await pass(10000);
    assert.equal(lists() - n, 1);
  },
  async "a cache change during a quiet load is read after it"() {
    const { v, cx, set, touch, pass, lists } = await open(answers());
    let go;
    set(async (args) => { if (what(args) === "doctor") await new Promise((r) => { go = r; }); return answers()(args); });
    v.load(cx, false);
    await flush();
    await touch(`${CACHES}/live`);
    await pass(2000);
    set(answers());
    const n = lists();
    go();
    await flush();
    await pass(10000);
    assert.equal(lists() - n, 1);
  },
  async "a fresh load's own writes don't reload"() {
    const { v, cx, set, touch, pass, lists } = await open(answers());
    let go;
    set(async (args) => { if (what(args) === "doctor") await new Promise((r) => { go = r; }); return answers()(args); });
    v.load(cx, true);
    await flush();
    await touch(`${CACHES}/live`);
    go();
    await flush();
    const n = lists();
    await pass(10000);
    assert.equal(lists() - n, 0);
  },
  async "a first load that hangs says so"() {
    const { v, pass, drawn } = await open(() => new Promise(() => {}));
    await pass(92000);
    assert.equal(v.loading, false);
    assert.match(drawn(), /it took longer than 90 s/);
    assert.doesNotMatch(drawn(), /No fleets/);
  },
  async "every fleet's caches are watched, a missing folder is tried again"() {
    const both = answers({ fleets: ok({ fleets: [{ name: "Personal", default: true, current: true, args: [] }, { name: "client", args: ["--fleet", "client"] }] }) });
    G.noFolder = (dir) => dir.endsWith("/client/live");
    const { v, load } = await open(both);
    assert.deepEqual([...v.cacheWatch].sort(), [`${CACHES}/bugsmash`, `${CACHES}/fleets/client/bugsmash`, `${CACHES}/fleets/client/github`, `${CACHES}/github`, `${CACHES}/live`]);
    G.noFolder = null;
    await load(false);
    assert.ok(v.cacheWatch.has(`${CACHES}/fleets/client/live`));
  },
};

G.notSetUp = JSON.parse(process.argv[2]);
let failed = 0;
for (const [name, t] of Object.entries(tests)) {
  try { await t(); console.log(`ok   ${name}`); } catch (e) { failed++; console.log(`FAIL ${name}\n${e.stack}`); }
}
process.exit(failed ? 1 : 0);
