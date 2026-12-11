// taw-fleet: the TAW Fleet dashboard, as a Herdr mod. It ships with taw-fleet
// (`taw-fleet herdr install`) and reads only taw-fleet's own --json output
// (schema 1, docs/json-contract.md in taw-fleet): every fleet on this Mac, a
// section each, its sites as the terminal dashboard shows them. Every read and
// action for a fleet runs taw-fleet with that fleet's args, so one fleet's
// settings never reach another's commands. Claude Code starts as `claude` from
// PATH in the theme's (or fleet's) folder, so the account follows the folder.
// Works as a full pane and as a 280–480 px block. Colors come from theme().
//
// Actions are the terminal dashboard's, by the same keys, and every one runs
// taw-fleet's CLI: a long one in a new Herdr tab (labelled role=fleet-<kind>
// site=<site> fleet=<fleet>, in the fleet's herdr_space when it names one);
// one that changes something asks first in Herdr's confirm dialog, then runs
// with --yes; one that has to show you something before you decide (a preview,
// a list, a review) asks in its tab, after showing it.
//
// Watch alerts (taw-fleet watch, each fleet's) show as Herdr toasts, beside
// the Mac's notifications: one copy of the mod, the leader, reads each fleet's
// `watch status --json` and toasts what's new; clicking one opens the
// dashboard on its site. What was toasted is kept in shared state, so a copy
// starting later, or Herdr after a restart, doesn't tell it again.
import { View, div } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle, InputState, Input } from "gpui-base";
import { exec, hc, run, theme, notify, nextCommand, checking, terminals, spaces, openOverlay, readTextFile, appHome, home, settings, window, shared, setShared, watchFolder, focused, panes, props } from "herdr";

const SCHEMA = 1;                 // the taw-fleet --json contract this mod reads
const REFRESH_MS = 5 * 60 * 1000; // a scan reads every theme's git: gently
const WIDE = 980;                 // a details column beside the list
const TABLE = 560;                // columns; narrower is a block's cards
// What a tab taw-fleet opens is for: its label is role=fleet-<kind>, never
// role=fleet alone (that's the desk's own). taw-fleet's herdr.Kinds.
const KINDS = ["chat", "handoff", "update", "work", "run"];

// Watch alerts. ALERTS is the shared state every copy sees: {lead, beat,
// seen: {fleet key: the newest alert's time told, ms}}. The leader beats
// every ALERT_TICK; a copy takes over when the beat is older than LEAD_STALE.
const ALERTS = "taw-fleet.alerts";
const ALERT_TICK = 60 * 1000;
const LEAD_STALE = 3 * 60 * 1000;
const ALERT_MAX_AGE = 15 * 60 * 1000; // older news was told by the Mac's notification
const ALERT_BURST = 4;                // more than this in one go: the rest as one toast
// A toast's level by watch's event kind (taw-fleet's watch.Event.Kind).
const LEVEL = {
  "deploy.failed": "error", "ci.failed": "error", "production.down": "error",
  "production.unverified": "warning",
  "production.up": "success", "pr.ready": "success", "report.ready": "success",
};

// SHOW is the shared record that asks an open dashboard to show a site:
// {fleet, site, theme, at} (fleet: the fleet's key, "default" for the default
// fleet; at: ms). A copy shows it when `at` is newer than what it last showed:
// on its next render, or at once on the taw-fleet.show command.
const SHOW = "taw-fleet.show";
// ICON is on every toast this mod posts (Herdr draws it in place of the dot).
const ICON = "mods/taw-fleet/icon.svg";
const toast = (n) => notify({ icon: ICON, ...n });
// ROUTER starts a router tab's name: a short-lived tab that finds the one
// dashboard tab (routeTo). Its full name is unique, so it can find itself.
const ROUTER = "TAW Fleet ·";

// dashboardTabs are the tabs holding a TAW Fleet pane, in Herdr's order
// (spaces, then tabs): alone when nothing else is in the tab.
function dashboardTabs() {
  const all = panes();
  const out = [];
  for (const s of spaces()) {
    for (const t of s.tabs ?? []) {
      const inTab = all.filter((p) => p.tab === t.id);
      const mine = inTab.find((p) => p.mod === "taw-fleet");
      if (mine) out.push({ tab: t.id, name: t.name, pane: mine.pane, alone: inTab.length === 1, space: s.id, spaceName: s.name, spaceActive: s.active, spaceTabs: (s.tabs ?? []).length });
    }
  }
  return out;
}

// bringForward shows a dashboard tab and gives it the keyboard.
function bringForward(d) {
  if (!d.spaceActive) run("space.select", { id: d.space });
  run("tab.select", { id: d.tab });
  run("pane.focus", { pane: d.pane });
}

// loginShell is the user's login shell (fish reads "$@" differently: zsh).
async function loginShell() {
  const r = await exec("/usr/bin/dscl", [".", "-read", home(), "UserShell"], { timeout: 5000 }).catch(() => null);
  const sh = (r?.stdout ?? "").match(/UserShell:\s*(\/\S+)/)?.[1] ?? "";
  return sh && !/\/fish$/.test(sh) ? sh : "/bin/zsh";
}

// inShell runs argv in the user's shell, as Herdr runs a tab's program: the
// shell stays when the program ends, so its output does too.
const inShell = (shell, argv) => [shell, "-lic", '"$@"; exec "$0" -li', shell, ...argv];

// ---- reading taw-fleet --------------------------------------------------

class SchemaError extends Error {}

async function installed() {
  try {
    const text = await readTextFile(`${appHome()}/mods/taw-fleet/install.json`);
    const exe = text ? JSON.parse(text).exe : null;
    if (typeof exe === "string" && exe.startsWith("/")) return exe;
  } catch (_) {}
  return "taw-fleet";
}

// lastLine is what a failed command said, without taw-fleet's prefix.
const lastLine = (r) => ((r.stderr || r.stdout || "").trim().split("\n").pop() || `taw-fleet exited ${r.code}`).replace(/^taw-fleet: /, "");

// tf runs taw-fleet and returns its JSON, after checking the schema.
async function tf(exe, args, timeout = 120000) {
  const r = await exec(exe, args, { cwd: home(), timeout });
  if (r.code !== 0) throw new Error(lastLine(r));
  let out;
  try { out = JSON.parse(r.stdout); } catch (_) { throw new Error("taw-fleet's answer wasn't JSON"); }
  if (out?.schema !== SCHEMA) {
    throw new SchemaError(`This view reads taw-fleet's JSON schema ${SCHEMA}; this taw-fleet printed ${out?.schema ?? "none"}. ` +
      "Update both: brew upgrade --cask taw-fleet, then taw-fleet herdr install.");
  }
  return out;
}

// text runs taw-fleet for what it prints (a prompt).
async function text(exe, args) {
  const r = await exec(exe, args, { cwd: home(), timeout: 120000 }).catch((e) => ({ code: 1, stdout: "", stderr: String(e) }));
  if (r.code !== 0) throw new Error(lastLine(r));
  return r.stdout;
}

/** @param {any} e */
const errText = (e) => String(e?.message ?? e);

const quiet = (p, empty) => p.catch((e) => { if (e instanceof SchemaError) throw e; return empty; });

// ---- small helpers -----------------------------------------------------

// when is a taw-fleet time (Go's, with nanoseconds) in ms; 0 if none.
const when = (at) => Date.parse(String(at ?? "").replace(/(\.\d{3})\d+/, "$1")) || 0;

function ago(at) {
  const t = when(at);
  if (!t) return "";
  const m = Math.max(0, Math.round((Date.now() - t) / 60000));
  if (m < 1) return "just now";
  if (m < 60) return `${m}m ago`;
  if (m < 48 * 60) return `${Math.round(m / 60)}h ago`;
  return `${Math.round(m / 1440)}d ago`;
}
const short = (v) => (v ?? "").replace(/^v/, "");
const tilde = (p) => (p && p.startsWith(home()) ? "~" + p.slice(home().length) : p ?? "");

// rows: one per TAW theme, as the terminal dashboard has them (a site with
// none still gets one).
function rowsOf(fleet) {
  const out = [];
  for (const s of fleet.sites) {
    const themes = (s.themes ?? []).filter((t) => t.is_taw);
    for (const t of themes.length ? themes : [null]) {
      out.push({ key: `${fleet.key}/${s.slug}/${t?.dir ?? ""}`, fleet, site: s, theme: t });
    }
  }
  return out;
}

// ---- the actions --------------------------------------------------------

// The theme flag, when the row has a theme.
const themeArgs = (r) => (r.theme ? ["--theme", r.theme.dir] : []);
const prsOf = (r) => (r.theme ? r.fleet.prs[`${r.site.slug}/${r.theme.dir}`]?.pull_requests ?? [] : []);
const noTheme = (r) => (r.theme ? "" : "no TAW theme");
const noProduction = (r) => (r.fleet.live[r.site.slug] ? "" : `no production URL: add production_url to [sites.${r.site.slug}]`);
const noRepo = (r) => (r.theme?.git?.repo ? "" : "no GitHub repository (no origin remote)");
const noBugSmash = (r) => (r.fleet.feedback[r.site.slug] ? "" : `no BugSmash project: add bugsmash_project to [sites.${r.site.slug}]`);
const blockTheme = (r) => noTheme(r) || (r.theme.kind === "block" ? "block themes don't sync the classic scaffold" : "");

// ACTIONS is every action, in the terminal dashboard's groups and keys
// (o also opens the site, as it did before). fleet: true acts on the
// selected row's fleet. off says why it can't run now ("" = it can).
const ACTIONS = [
  { group: "Site · Local", key: "w", title: "Work on it", tip: "Start the site, open the editor, run Vite and open the site once Vite answers", off: noTheme,
    run: (v, r, cx) => v.cliTab(r, "work", `work ${r.site.slug}`, ["work", r.site.slug, ...themeArgs(r)], cx) },
  { group: "Site · Local", key: "", title: "Stop work", tip: "Stop the theme's Vite and the site", off: noTheme,
    run: (v, r, cx) => v.background(r, "stopping…", ["work", r.site.slug, ...themeArgs(r), "--stop", "--yes"], `Stopped work on ${r.site.slug}`, cx) },
  { group: "Site · Local", key: "s", title: (r) => (r.site.status === "running" ? "Stop" : "Start"), tip: "Start or stop the site through the Local app (it must be open)",
    run: (v, r, cx) => {
      const stop = r.site.status === "running";
      v.ask(`${stop ? "Stop" : "Start"} ${r.site.slug}?`, `Through the Local app, which must be open.`,
        (cx) => v.background(r, stop ? "stopping…" : "starting…", [stop ? "stop" : "start", r.site.slug, "--yes"], `${r.site.slug} ${stop ? "stopped" : "started"}`, cx), cx);
    } },
  { group: "Site · Local", key: "R", title: "Restart", tip: "Stop, then start the site through Local",
    run: (v, r, cx) => v.ask(`Restart ${r.site.slug}?`, "Stop, then start it through the Local app, which must be open.",
      (cx) => v.background(r, "restarting…", ["restart", r.site.slug, "--yes"], `${r.site.slug} restarted`, cx), cx) },
  { group: "Site · Local", key: "b", title: "Open the site", tip: "The Local site in your browser", run: (v, r, cx) => v.openWith(r, "--browser", cx) },
  { group: "Site · Local", key: "B", title: "Open wp-admin", tip: "The Local site's wp-admin in your browser", run: (v, r, cx) => v.openWith(r, "--admin", cx) },
  { group: "Site · Local", key: "N", title: "Add a note", tip: "A note on the site for whoever looks at it next", run: (v, r, cx) => v.noteFocus(r, cx) },
  { group: "Site · Local", key: "T", title: "Tags", tip: "The site's tags (retainer, es, client:acme…): type them, or pick the fleet's; enter saves them in the settings",
    run: (v, r, cx) => v.tagsFocus(r, cx) },
  { group: "Site · Local", key: "I", title: "Set up the next thing", tip: "The next step of the site's SETUP checklist: a repository, the deploy, the update… or how to do it by hand; once live, its launch report", off: noTheme,
    run: (v, r, cx) => v.setupNext(r, cx) },
  { group: "Site · Local", key: "z", title: "Put back a restore point", tip: "Asks which point in its tab, then asks again before putting it back",
    run: (v, r, cx) => v.cliTab(r, "run", `restore ${r.site.slug}`, ["restore", r.site.slug], cx) },
  { group: "Site · Local", key: "n", fleet: true, title: "New site", tip: "Create a Local site with a TAW theme: the questions in its tab. Its password shows once, there",
    run: (v, r, cx) => v.cliTab({ fleet: r.fleet, site: null, theme: null }, "run", `new site`, ["create"], cx) },
  { group: "Site · Production", key: "P", title: "Open production", tip: "The production site in your browser", off: noProduction, run: (v, r, cx) => v.openWith(r, "--production", cx) },
  { group: "Site · Production", key: "L", fleet: true, title: "Check production now", tip: "Ask production, BugSmash and GitHub again, past the caches", run: (v, _r, cx) => v.load(cx, true) },
  { group: "Site · Production", key: "C", title: "Pull production content", tip: "Shows what would change in its tab, then asks before importing (a rollback snapshot is kept)", off: noProduction,
    run: (v, r, cx) => v.cliTab(r, "run", `pull ${r.site.slug}`, ["pull", r.site.slug, ...themeArgs(r)], cx) },
  { group: "Site · Production", key: "p", title: "Publish content", tip: "Local's content to production, after a review in your browser", off: noProduction,
    run: (v, r, cx) => v.cliTab(r, "run", `publish ${r.site.slug}`, ["publish", r.site.slug, ...themeArgs(r)], cx) },
  { group: "Site · Production", key: "x", title: "Undo the last publish", tip: "Shows what it would put back in its tab, then asks", off: noProduction,
    run: (v, r, cx) => v.cliTab(r, "run", `undo ${r.site.slug}`, ["publish", "undo", r.site.slug], cx) },
  { group: "Site · Production", key: "m", title: "Monthly report", tip: "This month's report so far, opened in your browser (nothing is sent)", off: noProduction,
    run: (v, r, cx) => v.cliTab(r, "run", `report ${r.site.slug}`, ["report", r.site.slug, "--open"], cx) },
  { group: "Site · Feedback", key: "F", title: "Open BugSmash comments", tip: "The site's review page in BugSmash", off: noBugSmash,
    run: (v, r, cx) => v.openURL(r.fleet.feedback[r.site.slug]?.url, cx) },
  { group: "Site · Feedback", key: "X", title: "Resolve comments with Claude", tip: "Claude Code in the theme folder with the resolve-comments skill; it plans first and asks before anything reaches production",
    off: (r) => noTheme(r) || noBugSmash(r) || (r.fleet.feedback[r.site.slug]?.open ? "" : "no open comments"),
    run: (v, r, cx) => v.claudeWith(r, "comments", ["comments", r.site.slug, "--prompt", ...themeArgs(r)], cx) },
  { group: "Theme · Code", key: "c", title: "Claude here", tip: "Claude Code in this theme's folder", run: (v, r, cx) => v.claude(r.fleet, r.theme?.real_path ?? r.site.path, r.site.slug, "chat", "", cx) },
  { group: "Theme · Code", key: "a", title: "Ask Claude… (a skill)", tip: "Pick one of the theme's skills (or the fleet's): Claude Code starts on it, with what taw-fleet knows about the site", off: noTheme,
    run: (v, r, cx) => v.skillsOpen(r, cx) },
  { group: "Theme · Code", key: "e", title: "Open in editor", tip: "The theme folder in your editor", run: (v, r, cx) => v.openWith(r, "--editor", cx) },
  { group: "Theme · Code", key: "f", title: "Show in Finder", tip: "The theme folder in Finder", run: (v, r, cx) => v.openWith(r, "--finder", cx) },
  { group: "Theme · Code", key: "t", title: "Open a terminal", tip: "A Herdr tab in the theme folder",
    run: (v, r, cx) => v.openTab({ fleet: r.fleet, site: r.site.slug, kind: "run", name: r.site.slug, folder: r.theme?.real_path ?? r.site.path }, cx) },
  { group: "Theme · Update", key: "u", title: "Update this site", tip: "The whole update, as the theme's taw.json says, ending in a pull request", off: noTheme,
    run: (v, r, cx) => v.ask(`Update ${r.theme.dir}?`,
      `On a new branch: taw/core, the framework files, the migrations and the checks, then a pull request. It runs in a new tab; if it stops, it says how to go on.`,
      (cx) => v.cliTab(r, "update", `update ${r.site.slug}`, ["update", r.site.slug, ...themeArgs(r), "--yes"], cx), cx) },
  { group: "Theme · Update", key: "U", fleet: true, title: "Update all", tip: "Every client theme that needs it, one after another. Its tab lists what it leaves out, then asks",
    run: (v, r, cx) => v.cliTab({ fleet: r.fleet, site: null, theme: null }, "update", "update all", ["update", "--all"], cx) },
  { group: "Theme · Update", key: "A", title: "Update with an agent", tip: "Claude Code updates this theme's taw/core and scaffold with the update prompt", off: noTheme,
    run: (v, r, cx) => v.claudeWith(r, "handoff", ["handoff", r.site.slug, ...themeArgs(r)], cx) },
  { group: "Theme · Update", key: "y", title: "Check against the scaffold", tip: "Which framework files differ from the taw-theme scaffold. Read-only", off: blockTheme,
    run: (v, r, cx) => v.cliTab(r, "run", `sync ${r.site.slug}`, ["sync", r.site.slug, ...themeArgs(r)], cx) },
  { group: "Theme · Update", key: "Y", fleet: true, title: "Check every theme", tip: "The scaffold check on every classic TAW theme. Read-only",
    run: (v, r, cx) => v.cliTab({ fleet: r.fleet, site: null, theme: null }, "run", "sync all", ["sync", "--all"], cx) },
  { group: "Theme · Update", key: "S", title: "Apply the scaffold (Tier 1)", tip: "Write the framework-owned files that differ from the scaffold", off: blockTheme,
    run: (v, r, cx) => v.ask(`Apply the scaffold to ${r.theme.dir}?`, "Writes the framework-owned files that differ from the taw-theme scaffold (Tier 1). Tier 2 stays for you to review.",
      (cx) => v.cliTab(r, "run", `sync ${r.site.slug}`, ["sync", r.site.slug, ...themeArgs(r), "--apply", "--yes"], cx), cx) },
  { group: "Theme · Git & GitHub", key: "g", title: "Open the repository", tip: "The theme's repository on GitHub", off: noRepo, run: (v, r, cx) => v.openWith(r, "--github", cx) },
  { group: "Theme · Git & GitHub", key: "G", title: "Open pull requests", tip: "The theme's open pull requests on GitHub", off: noRepo, run: (v, r, cx) => v.openWith(r, "--prs", cx) },
  { group: "Theme · Git & GitHub", key: "M", title: "Merge a pull request", tip: "Merge the theme's pull request (a client theme's deploys production), then follow the deploy in its tab",
    off: (r) => noTheme(r) || (prsOf(r).length ? "" : "no open pull request"),
    run: (v, r, cx) => {
      const prs = prsOf(r);
      const args = ["merge", r.site.slug, ...themeArgs(r)];
      if (prs.length !== 1) { v.cliTab(r, "run", `merge ${r.site.slug}`, args, cx); return; } // its tab asks which
      const pr = prs[0];
      v.ask(`Merge #${pr.number} into ${r.theme.git?.default_branch ?? "the default branch"}?`,
        `“${pr.title}” (${pr.branch}, checks: ${pr.checks}). Merging a client theme deploys production; its tab follows the deploy.`,
        (cx) => v.cliTab(r, "run", `merge ${r.site.slug}`, [...args, "--pr", String(pr.number), "--yes"], cx), cx);
    } },
  { group: "Theme · Git & GitHub", key: "D", title: "Back to the site's branch", tip: "Switch the theme to its default branch",
    off: (r) => {
      const g = r.theme?.git;
      if (!g) return "the theme isn't its own git repository";
      if (!g.default_branch) return "its default branch isn't known";
      if (!g.detached && g.branch === g.default_branch) return `already on ${g.default_branch}`;
      if (g.dirty) return "uncommitted changes: commit or stash first";
      return "";
    },
    run: (v, r, cx) => v.ask(`Switch ${r.theme.dir} to ${r.theme.git.default_branch}?`,
      `From ${r.theme.git.detached ? "a detached HEAD" : r.theme.git.branch}. A branch that tracks another repository is deleted afterwards when it has nothing of its own; other branches are kept.`,
      (cx) => v.background(r, "switching…", ["branch", r.site.slug, ...themeArgs(r), "--yes"], `${r.theme.dir} is on ${r.theme.git.default_branch}`, cx), cx) },
  { group: "App", key: ">", fleet: true, title: "Chat with Claude", tip: "Claude Code in the fleet's folder, with taw-fleet's tools",
    off: (r) => (r.fleet.info.folder ? "" : "the fleet has no folder"), run: (v, r, cx) => v.claude(r.fleet, r.fleet.info.folder, "", "chat", "", cx) },
  { group: "App", key: "r", fleet: true, title: "Refresh", tip: "Read every fleet again", run: (v, _r, cx) => v.load(cx, false) },
];
const BY_KEY = new Map(ACTIONS.filter((a) => a.key).map((a) => [a.key, a]));
BY_KEY.set("o", BY_KEY.get("b"));
BY_KEY.set("#", BY_KEY.get("T")); // as in the terminal dashboard (Option+3 on a Spanish keyboard)
const GROUPS = [...new Set(ACTIONS.map((a) => a.group))];
const titleOf = (a, r) => (typeof a.title === "function" ? a.title(r) : a.title);

// ---- the view ----------------------------------------------------------

let copies = 0;

export default class TawFleet extends View {
  init(given, cx) {
    this.fleets = [];      // [{key, name, mark, info, args, sites, findings, live, feedback, prs, error}]
    this.error = null;     // what stops the whole view (schema, no taw-fleet)
    this.loading = false;
    this.sel = null;       // a row's key
    this.open = new Set(); // rows showing their details (cards)
    this.notes = {};       // site key → {at, list, error}
    this.busy = {};        // site key → what runs in the background
    this.prs = {};         // fleet key → its pull requests, kept between quiet loads
    this.width = 0;
    this.copy = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}${++copies}`; // this copy: confirm tokens, the alerts' leader
    // A tab opened on a site (a toast's click, a Mac notification's): props
    // {fleet, site, theme, space?} (space: the fleet's herdr_space, by name).
    const p = (checking() ? null : props()) ?? given ?? {};
    this.goto = p.site ? { fleet: String(p.fleet ?? ""), site: String(p.site), theme: String(p.theme ?? "") } : null;
    // A router tab: props {route: true, tab: the tab's own (unique) name,
    // space?: the fleet's herdr_space}. See routeTo.
    this.route = p.route && p.tab ? { tab: String(p.tab), space: String(p.space ?? "") } : null;
    this.routes = 0;
    this.watching = new Map(); // folder → its FolderWatch, while leading
    this.splits = [];      // terminals of the splits this copy opened below it
    this.asked = 0;
    this.pending = null;   // {token, fn}: what the confirm dialog runs
    this.typing = null;    // the input that has the keyboard: "note", "tags", "skills"
    this.tagging = null;   // the row whose tags are being typed
    this.skillsFor = null; // the row whose skills show
    this.skillLists = {};  // row key → {loading, list, error}
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    if (checking()) return;
    this.shownAt = /** @type {any} */ (shared(SHOW))?.at ?? 0; // an older request isn't this copy's
    const input = (name, placeholder, submit) => {
      const s = InputState.new({ placeholder });
      s.on("submit", (_e, cx) => submit(cx));
      s.on("change", (_e, cx) => cx.notify());
      s.on("focus", (_e, cx) => { this.typing = name; cx.notify(); });
      s.on("blur", (_e, cx) => { if (this.typing === name) this.typing = null; cx.notify(); });
      return s;
    };
    this.note = input("note", "A note for whoever looks next… (enter adds it)", (cx) => this.addNote(cx));
    this.tags = input("tags", "Tags, by spaces: retainer es client:acme… (enter saves, esc leaves)", (cx) => this.saveTags(cx));
    this.skillFilter = input("skills", "Type to find a skill: what you want done, or its name (enter starts the first)", (cx) => {
      const r = this.rows().find((x) => x.key === this.skillsFor);
      const first = r && this.skillsMatching(r)[0];
      if (first) this.runSkill(r, first, cx);
    });
    cx.spawn(async (cx) => {
      this.exe = await installed();
      this.load(cx, false);
    });
    cx.spawn(async () => { this.shell = await loginShell(); });
    // Opened to find the dashboard (the palette, a toast's click, a Mac
    // notification's): there is only ever one dashboard tab.
    if (this.route) cx.spawn(async (cx) => this.routeTo(cx));
    cx.timer.every(REFRESH_MS, (cx) => {
      if (window()?.visible === false) { this.stale = true; return; }
      this.load(cx, false);
    });
    cx.timer.every(ALERT_TICK, (cx) => this.alerts(cx));
    cx.spawn(async (cx) => {
      for (;;) {
        const c = await nextCommand();
        if (c === "focus") this.handle.focus();
        else if (c === "refresh") this.load(cx, true);
        else if (c === "show") { if (this.showShared()) this.handle.focus(); }
        else if (this.pending && c === this.pending.token) { const { fn } = this.pending; this.pending = null; fn(cx); }
        cx.notify();
      }
    });
  }

  async close() {
    this.note?.release();
    this.tags?.release();
    this.skillFilter?.release();
    this.stopWatching();
    const s = /** @type {any} */ (shared(ALERTS));
    if (s?.lead === this.copy) setShared(ALERTS, { ...s, lead: null, beat: 0 }); // another copy takes over
  }

  // load reads every fleet: fresh asks GitHub, production and BugSmash;
  // otherwise taw-fleet's caches answer. Pull requests have no cache: they
  // are read on the first load and on fresh ones, and kept in between.
  load(cx, fresh) {
    if (this.loading || !this.exe) return;
    this.loading = true;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const list = (await tf(this.exe, ["fleets", "--json"], 30000)).fleets ?? [];
        const offline = fresh ? [] : ["--offline"];
        const fleets = await Promise.all(list.map(async (listed) => {
          const args = listed.args ?? [];
          const key = listed.default ? "default" : listed.name;
          const f = { key, name: listed.name, mark: listed.mark ?? "", info: listed, args, sites: [], findings: {}, live: {}, feedback: {}, prs: this.prs[key] ?? {} };
          try {
            // A fleet's own mark, folder and Herdr space come from its own
            // settings, read by taw-fleet run on that fleet.
            if (!listed.current) {
              const own = (await tf(this.exe, [...args, "fleets", "--json"], 30000)).fleets?.find((x) => x.current);
              if (own) f.info = { ...own, args, default: listed.default, current: false };
            }
            f.mark = f.info.mark ?? "";
            const sites = await tf(this.exe, [...args, "list", "--json", ...offline]);
            f.name = sites.fleet ?? f.name;
            f.sites = sites.sites ?? [];
            f.scannedAt = sites.scanned_at;
            f.latest = sites.latest ?? {};
            const wantPRs = fresh || !this.prs[key];
            const [doc, live, fb, prs] = await Promise.all([
              quiet(tf(this.exe, [...args, "doctor", "--json", "--offline"]), {}),
              quiet(tf(this.exe, [...args, "live", "--json", ...offline], 60000), {}),
              quiet(tf(this.exe, [...args, "comments", "--json", ...offline], 60000), {}),
              wantPRs ? quiet(tf(this.exe, [...args, "prs", "--json"], 60000), null) : null,
            ]);
            for (const x of doc.findings ?? []) (f.findings[x.site] ??= []).push(x);
            f.live = live.production ?? {};
            f.feedback = fb.comments ?? {};
            if (prs) {
              f.prs = {};
              for (const t of prs.themes ?? []) if (t.github) f.prs[`${t.site}/${t.theme}`] = t.github;
              this.prs[key] = f.prs;
            }
          } catch (e) {
            if (e instanceof SchemaError) throw e;
            f.error = errText(e);
          }
          return f;
        }));
        // The current fleet (what taw-fleet picks with no flags) first.
        fleets.sort((a, b) => Number(b.info.current) - Number(a.info.current));
        this.fleets = fleets;
        this.error = null;
        this.updated = Date.now();
        const rows = this.rows();
        if (!rows.some((r) => r.key === this.sel)) this.sel = rows[0]?.key ?? null;
        if (this.goto) this.goTo(rows);
      } catch (e) {
        this.error = errText(e);
      } finally {
        this.loading = false;
        cx.notify();
      }
    });
  }

  // goTo selects and opens the site a toast's click asked for.
  goTo(rows) {
    const g = this.goto;
    this.goto = null;
    const ofSite = rows.filter((r) => r.fleet.key === g.fleet && r.site.slug === g.site);
    const r = ofSite.find((x) => x.theme?.dir === g.theme) ?? ofSite[0];
    if (!r) return;
    this.sel = r.key;
    this.open.add(r.key);
    this.scroll.scroll_to_item(this.itemIndex(r.key));
  }

  // showShared shows the site the SHOW record asks for, once per request.
  showShared() {
    const s = /** @type {any} */ (shared(SHOW));
    if (!s?.site || !(s.at > this.shownAt) || !this.fleets.length) return false;
    this.shownAt = s.at;
    this.goto = { fleet: String(s.fleet ?? ""), site: String(s.site), theme: String(s.theme ?? ""), space: "", stay: true };
    this.goTo(this.rows());
    return true;
  }

  // ownPane is this copy's pane when it has the keyboard (a tab or split of
  // its own; a layout block isn't a pane), else null.
  ownPane() {
    const f = focused();
    const p = f?.pane ? panes().find((x) => x.pane === f.pane) : null;
    return p?.mod === "taw-fleet" ? p : null;
  }

  // routeTo is a router tab's whole job: there is only ever one dashboard
  // tab. The tab finds itself by the unique name it was opened with (not by
  // the keyboard, which a new tab may not have yet). With a dashboard tab
  // open, it hands the site over (the SHOW record), brings that tab forward
  // and closes. With none, it becomes the dashboard: named "TAW Fleet", in the
  // fleet's Herdr space (it moves there when it opened elsewhere). It never
  // closes the last tab of a space.
  async routeTo(cx) {
    let mine = null;
    for (let i = 0; i < 20 && !mine; i++) {
      mine = dashboardTabs().find((d) => d.name === this.route.tab) ?? null;
      if (!mine) await cx.sleep(50);
    }
    if (!mine) return; // not found: it stays, as a dashboard
    const g = this.goto;
    if (g) {
      this.shownAt = Date.now();
      setShared(SHOW, { fleet: g.fleet, site: g.site, theme: g.theme, at: this.shownAt });
    }
    let wantName = this.route.space;
    const others = dashboardTabs().filter((d) => d.tab !== mine.tab && !d.name.startsWith(ROUTER));
    if (others.length) {
      const target = others.find((d) => d.spaceName === wantName) ?? others[0]; // else the first, in Herdr's order
      bringForward(target);
      run("taw-fleet.show");
      if (mine.spaceTabs > 1) run("tab.close", { id: mine.tab });
      return;
    }
    if (!wantName) {
      // The palette's: the current fleet's space, once taw-fleet says it.
      for (let i = 0; i < 100 && !this.exe; i++) await cx.sleep(50);
      wantName = this.exe ? (await quiet(tf(this.exe, ["fleets", "--json"], 30000), {})).fleets?.find((x) => x.current)?.herdr_space ?? "" : "";
    }
    const want = wantName ? spaces().find((s) => s.name === wantName) : null;
    if (want && want.id !== mine.space && mine.spaceTabs > 1) {
      run("tab.new", { mod: "taw-fleet", name: "TAW Fleet", space: want.id, props: { ...(g ?? {}), stay: true } });
      run("tab.close", { id: mine.tab });
      return;
    }
    run("tab.rename", { id: mine.tab, name: "TAW Fleet" });
    bringForward(mine);
  }

  // ---- watch alerts, as toasts ----

  // alerts runs on every copy's tick; only the leader (the first copy to find
  // no fresh leader) reads each fleet's watch and toasts what's new.
  // A copy that takes the lead only claims it on that tick and toasts from
  // the next one, if it still leads: a leader that was only late (the desk
  // after a restart) beats again in between and keeps it, and nothing is
  // told twice.
  alerts(cx) {
    if (!this.exe || this.alerting || !this.fleets.length) return;
    const s = /** @type {any} */ (shared(ALERTS)) ?? {};
    const now = Date.now();
    const beat = s.beat > 0 && s.beat < 1e12 ? s.beat * 1000 : s.beat ?? 0; // seconds, from a writer that used them
    if (s.lead && s.lead !== this.copy && now - beat < LEAD_STALE) {
      this.stopWatching();
      return;
    }
    const claimed = s.lead !== this.copy;
    setShared(ALERTS, { ...s, lead: this.copy, beat: now });
    if (claimed) return;
    this.alerting = true;
    cx.spawn(async (cx) => {
      try {
        for (const f of this.fleets) await this.alertsOf(f, cx);
      } finally {
        this.alerting = false;
      }
    });
  }

  // alertsOf toasts a fleet's new alerts, read with that fleet's own args.
  // The first read only notes where the fleet's alerts are.
  async alertsOf(f, cx) {
    let st;
    try {
      st = await tf(this.exe, [...f.args, "watch", "status", "--json"], 30000);
    } catch (_) {
      return; // the next tick asks again
    }
    if (typeof st.log === "string") this.watchFor(st.log.replace(/\/[^/]+$/, ""), cx);
    const events = st.recent ?? [];
    const newest = events.reduce((m, e) => Math.max(m, when(e.at)), 0);
    const all = /** @type {any} */ (shared(ALERTS)) ?? {};
    if (all.lead !== this.copy) return; // another took the lead while this one read
    const seen = all.seen?.[f.key];
    if (seen === undefined || newest > seen) {
      setShared(ALERTS, { ...all, seen: { ...all.seen, [f.key]: Math.max(newest, seen ?? 0) || Date.now() } });
    }
    if (seen === undefined) return;
    const now = Date.now();
    const fresh = events.filter((e) => when(e.at) > seen && now - when(e.at) < ALERT_MAX_AGE).reverse(); // oldest first
    const shown = fresh.length > ALERT_BURST ? fresh.slice(-(ALERT_BURST - 1)) : fresh;
    const label = [f.mark, f.name].filter(Boolean).join(" "); // every alert names its fleet
    if (shown.length < fresh.length) {
      const more = fresh.length - shown.length;
      toast({ title: `${label} · ${more} more alerts`, body: `${["taw-fleet", ...f.args, "watch", "status"].join(" ")} lists them all.`, level: "info", action: this.dashboardAction(f, "") });
    }
    for (const e of shown) {
      const who = e.site ? ` · ${e.name || e.site}` : "";
      toast({ title: `${label} · ${e.title}${who}`, body: e.body ?? "", level: LEVEL[e.kind] ?? "info", action: this.dashboardAction(f, e.site ?? "", e.theme ?? "") });
    }
  }

  // dashboardAction is a toast's click: a router tab (routeTo) that shows
  // the site in the one dashboard tab, opening it in the fleet's space when
  // none is open. A toast's action is a single command, and a mod command
  // reaches only a copy on screen, so the router is a tab of its own.
  dashboardAction(f, site, themeDir = "") {
    const name = `${ROUTER}${this.copy}-${++this.routes}`;
    /** @type {any} */
    const args = { mod: "taw-fleet", name, props: { route: true, tab: name, fleet: f.key, site, theme: themeDir, space: f.info.herdr_space ?? "" } };
    const space = this.spaceFor(f);
    if (space) args.space = space;
    return { name: "tab.new", args };
  }

  // watchFor wakes the leader when a fleet's watch writes its state, so a
  // toast comes with the Mac's notification rather than up to a tick later.
  watchFor(dir, cx) {
    if (this.watching.has(dir)) return;
    this.watching.set(dir, null);
    cx.spawn(async (cx) => {
      try {
        for (;;) {
          const w = watchFolder(dir);
          this.watching.set(dir, w);
          const got = await w;
          if (!got.length || !this.watching.has(dir)) break; // cancelled
          this.alerts(cx);
        }
      } catch (_) {
        // no such folder yet: the tick still reads it
      } finally {
        this.watching.delete(dir);
      }
    });
  }

  stopWatching() {
    for (const w of this.watching.values()) w?.cancel();
    this.watching.clear();
  }

  rows() { return this.fleets.flatMap(rowsOf); }
  row() { return this.rows().find((r) => r.key === this.sel) ?? null; }

  // notesFor reads a site's notes (show --json) when its details open.
  notesFor(row, cx) {
    const k = `${row.fleet.key}/${row.site.slug}`;
    const n = this.notes[k];
    if (n && (n.loading || Date.now() - n.at < 60000)) return n;
    this.notes[k] = { loading: true, at: Date.now(), list: n?.list ?? [] };
    cx.spawn(async (cx) => {
      try {
        const out = await tf(this.exe, [...row.fleet.args, "show", row.site.slug, "--json", "--offline"]);
        this.notes[k] = { at: Date.now(), list: out.notes ?? [] };
      } catch (e) {
        this.notes[k] = { at: Date.now(), list: [], error: errText(e) };
      }
      cx.notify();
    });
    return this.notes[k];
  }

  // ---- running things ----

  // spaceFor is the Herdr space a fleet's tabs open in: the one its
  // herdr_space names, else the one shown.
  spaceFor(fleet) {
    const name = fleet.info.herdr_space;
    return name ? spaces().find((s) => s.name === name)?.id ?? null : null;
  }

  // openTab opens a Herdr tab and labels its terminal role=fleet-<kind>
  // site=<site> fleet=<fleet>. Herdr doesn't say which terminal it made, so
  // the new one is found in the terminal list.
  /** @param {{fleet: any, site: string, kind: string, name: string, folder: string, argv?: string[], task?: string}} tab */
  openTab({ fleet, site, kind, name, folder, argv, task }, cx) {
    if (!KINDS.includes(kind)) throw new Error(`no such tab kind: ${kind}`);
    const before = new Set(terminals().map((t) => t.address));
    const args = { name, folder: folder || home(), focus: true };
    if (argv) args.argv = argv;
    if (task) args.task = task;
    const space = this.spaceFor(fleet);
    if (space) args.space = space;
    run("tab.new", args);
    this.labelNew(before, { fleet, site, kind, argv, folder: args.folder }, null, cx);
  }

  // labelNew finds the terminal Herdr just made (not in before; by its argv,
  // then its folder, when several are new) and labels it role=fleet-<kind>
  // site=<site> fleet=<fleet>; found gets its address.
  labelNew(before, { fleet, site, kind, argv, folder }, found, cx) {
    const labels = [`role=fleet-${kind}`, ...(site ? [`site=${site}`] : []), `fleet=${fleet.name}`];
    cx.spawn(async (cx) => {
      for (let i = 0; i < 15; i++) {
        await cx.sleep(200);
        const fresh = terminals().filter((t) => !before.has(t.address) && t.state === "live");
        let mine = fresh;
        if (mine.length > 1 && argv) mine = fresh.filter((t) => JSON.stringify((t.argv ?? []).slice(-argv.length)) === JSON.stringify(argv));
        if (mine.length > 1) mine = fresh.filter((t) => t.cwd === folder);
        if (mine.length === 1) {
          found?.(mine[0].address);
          await hc(["label", mine[0].address, ...labels]).catch(() => {});
          return;
        }
      }
    });
  }

  // openSplit runs argv in a terminal below the dashboard's own pane, in
  // folder. A split from an earlier action that has finished (back at its
  // shell) makes room for it; one still running gets it beside it instead,
  // so the dashboard keeps its height.
  /** @param {{fleet: any, site: string, kind: string, name: string, folder: string, argv: string[]}} split */
  openSplit({ fleet, site, kind, name, folder, argv }, me, cx) {
    if (!KINDS.includes(kind)) throw new Error(`no such tab kind: ${kind}`);
    const ours = panes().filter((p) => p.tab === me.tab && this.splits.includes(p.terminal));
    for (const p of ours.filter((x) => x.program?.shell)) run("pane.close", { pane: p.pane });
    const busy = ours.filter((x) => !x.program?.shell);
    this.splits = busy.map((p) => p.terminal);
    const before = new Set(terminals().map((t) => t.address));
    const at = busy.at(-1);
    run("pane.focus", { pane: at ? at.pane : me.pane });
    // terminal.open runs argv bare (the pane would end with it): in the
    // user's shell, as a tab's program runs, it keeps its output and a shell.
    const wrapped = inShell(this.shell ?? "/bin/zsh", argv);
    run("terminal.open", { argv: wrapped, folder: folder || home(), place: at ? "right" : "down", name });
    this.labelNew(before, { fleet, site, kind, argv: wrapped, folder: folder || home() }, (t) => this.splits.push(t), cx);
  }

  // cliTab runs taw-fleet on the row's fleet in the theme's folder (the
  // fleet's for the whole fleet): in a split below the dashboard when it's a
  // pane of its own, else in a new tab. Either stays when the command ends.
  cliTab(r, kind, name, args, cx) {
    const folder = r.theme?.real_path ?? r.site?.path ?? r.fleet.info.folder ?? home();
    const job = { fleet: r.fleet, site: r.site?.slug ?? "", kind, name, folder, argv: [this.exe, ...r.fleet.args, ...args] };
    const me = this.ownPane();
    if (me) this.openSplit(job, me, cx);
    else this.openTab(job, cx);
  }

  // claude opens Claude Code in a new tab in folder, with task as its first
  // message. A fleet other than the default keeps its settings for any
  // taw-fleet Claude runs.
  claude(fleet, folder, site, kind, task, cx) {
    if (!folder) return;
    const argv = fleet.info.default ? ["claude"] : ["env", `TAW_FLEET_CONFIG=${fleet.info.settings}`, "claude"];
    this.openTab({ fleet, site, kind, name: site ? `claude ${site}` : `claude ${fleet.name}`, folder, argv, task }, cx);
  }

  // claudeWith asks taw-fleet for the prompt (the same one the terminal
  // dashboard hands Claude), then opens Claude Code with it.
  claudeWith(r, what, args, cx) {
    const k = `${r.fleet.key}/${r.site.slug}`;
    this.busy[k] = "writing the prompt…";
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const prompt = (await text(this.exe, [...r.fleet.args, ...args])).trim();
        if (!prompt) throw new Error("taw-fleet printed no prompt");
        this.claude(r.fleet, r.theme?.real_path ?? r.site.path, r.site.slug, "handoff", prompt, cx);
      } catch (e) {
        toast({ title: `Couldn't start Claude (${what}) on ${r.site.slug}`, body: errText(e), level: "error" });
      } finally {
        delete this.busy[k];
        cx.notify();
      }
    });
  }

  // background runs a short taw-fleet command, then says how it went and
  // reads the fleet again.
  background(r, doing, args, done, cx) {
    const k = `${r.fleet.key}/${r.site.slug}`;
    this.busy[k] = doing;
    cx.notify();
    cx.spawn(async (cx) => {
      const res = await exec(this.exe, [...r.fleet.args, ...args], { cwd: home(), timeout: 300000 }).catch((e) => ({ code: 1, stdout: "", stderr: String(e) }));
      delete this.busy[k];
      if (res.code === 0) toast({ title: done, level: "success" });
      else toast({ title: `${r.site.slug}: ${args[0]} didn't finish`, body: lastLine(res), level: "error" });
      this.load(cx, false);
    });
  }

  // ask opens Herdr's confirm dialog; Confirm runs fn. The dialog runs a
  // command of this mod (taw-fleet.yes-…) that only this copy knows.
  ask(title, detail, fn, cx) {
    const token = `yes-${this.copy}-${++this.asked}`;
    this.pending = { token, fn };
    openOverlay({ mod: "confirm", kind: "dialog", width: 460, height: 220, props: { title, detail, command: { name: `taw-fleet.${token}`, args: {} } } });
    cx.notify();
  }

  // openWith runs `taw-fleet open <site> <flag>` on the row's fleet.
  openWith(row, flag, cx) {
    const args = [...row.fleet.args, "open", row.site.slug, flag, ...themeArgs(row)];
    cx.spawn(async () => {
      const r = await exec(this.exe, args, { cwd: home(), timeout: 30000 }).catch((e) => ({ code: 1, stdout: "", stderr: String(e) }));
      if (r.code !== 0) toast({ title: `Couldn't open ${row.site.slug}`, body: lastLine(r), level: "error" });
    });
  }

  // openURL opens a web page taw-fleet's JSON gave.
  openURL(url, cx) {
    if (!/^https:\/\//.test(url ?? "")) return;
    cx.spawn(async () => { await exec("/usr/bin/open", [url], { timeout: 15000 }).catch(() => {}); });
  }

  // noteFocus shows the row's details and puts the keyboard in its note.
  noteFocus(r, cx) {
    this.sel = r.key;
    this.open.add(r.key);
    cx.notify();
    cx.spawn(async (cx) => { await cx.sleep(50); this.note.focus(); cx.notify(); });
  }

  // tagsFocus shows the row's details with its tags in a box to edit.
  tagsFocus(r, cx) {
    this.sel = r.key;
    this.open.add(r.key);
    this.tagging = r.key;
    this.tags.set_value((r.site.tags ?? []).join(" "));
    cx.notify();
    cx.spawn(async (cx) => { await cx.sleep(50); this.tags.focus(); cx.notify(); });
  }

  // fleetTags are every tag the fleet's sites have, for picking.
  fleetTags(f) {
    return [...new Set(f.sites.flatMap((s) => s.tags ?? []))].sort();
  }

  // saveTags sets the tags typed (all of them: replacing the old ones;
  // none: clearing them) through `taw-fleet tag`.
  saveTags(cx) {
    const r = this.rows().find((x) => x.key === this.tagging);
    if (!r) return;
    const words = this.tags.value().split(/[\s,]+/).filter(Boolean);
    this.tagging = null;
    this.tags.blur();
    this.handle.focus();
    const args = words.length ? ["tag", r.site.slug, ...words, "--yes"] : ["tag", r.site.slug, "--clear", "--yes"];
    this.background(r, "saving its tags…", args, `${r.site.slug}: ${words.length ? words.join(" ") : "no tags"}`, cx);
  }

  // skillsOpen lists the theme's skills (and the fleet's) in its details,
  // with a box to find one.
  skillsOpen(r, cx) {
    this.sel = r.key;
    this.open.add(r.key);
    this.skillsFor = r.key;
    this.skillFilter.set_value("");
    const had = this.skillLists[r.key];
    if (!had || had.error) {
      this.skillLists[r.key] = { loading: true, list: [] };
      cx.spawn(async (cx) => {
        try {
          const out = await tf(this.exe, [...r.fleet.args, "skills", r.site.slug, ...themeArgs(r), "--json", "--offline"]);
          this.skillLists[r.key] = { list: out.skills ?? [] };
        } catch (e) {
          this.skillLists[r.key] = { list: [], error: errText(e) };
        }
        cx.notify();
      });
    }
    cx.notify();
    cx.spawn(async (cx) => { await cx.sleep(50); this.skillFilter.focus(); cx.notify(); });
  }

  skillsMatching(r) {
    const q = (this.skillFilter?.value() ?? "").trim().toLowerCase();
    const list = this.skillLists[r.key]?.list ?? [];
    return q ? list.filter((s) => `${s.name} ${s.description ?? ""}`.toLowerCase().includes(q)) : list;
  }

  // runSkill starts Claude Code on a skill: a theme's in the theme folder,
  // with taw-fleet's first message for it; a fleet skill in the fleet folder.
  runSkill(r, sk, cx) {
    this.skillsFor = null;
    this.skillFilter.blur();
    this.handle.focus();
    if (sk.owner === "taw-fleet") {
      const prompt = `Use the ${sk.name} skill.`;
      this.claude(r.fleet, r.fleet.info.folder, "", "chat", prompt, cx);
      return;
    }
    this.claudeWith(r, sk.name, ["skills", r.site.slug, sk.name, ...themeArgs(r)], cx);
  }

  // setupNext is I: the next step of the site's SETUP checklist (taw-fleet
  // ready), as the terminal dashboard does it: its action when it has a key,
  // the repository or the deploy setup in a split, the launch report once
  // the site is live, else how to do it by hand.
  setupNext(r, cx) {
    const k = `${r.fleet.key}/${r.site.slug}`;
    this.busy[k] = "reading its setup…";
    cx.notify();
    cx.spawn(async (cx) => {
      let steps = null;
      try {
        const out = await tf(this.exe, [...r.fleet.args, "ready", r.site.slug, "--json", "--offline"]);
        steps = (out.themes ?? []).find((x) => x.theme === r.theme.dir)?.steps ?? null;
      } catch (e) {
        toast({ title: `Couldn't read ${r.site.slug}'s setup`, body: errText(e), level: "error" });
        return;
      } finally {
        delete this.busy[k];
        cx.notify();
      }
      const next = steps?.find((s) => !s.done && !s.later);
      const live = Boolean(r.fleet.live[r.site.slug]);
      if (!steps) toast({ title: `${r.site.slug}: nothing to set up`, body: "Not a client site's theme, or the site left WordPress.", level: "info" });
      else if (next?.key === "I" && next.name === "Deploy") this.cliTab(r, "run", `deploy ${r.site.slug}`, ["deploy", "setup", r.site.slug, ...themeArgs(r)], cx);
      else if (next?.key === "I") this.cliTab(r, "run", `repo ${r.site.slug}`, ["repo", r.site.slug, ...themeArgs(r)], cx);
      else if (next?.key && BY_KEY.has(next.key)) this.act(BY_KEY.get(next.key), r, cx);
      else if (live) this.cliTab(r, "run", `launch ${r.site.slug}`, ["launch-report", r.site.slug, ...themeArgs(r), "--open"], cx);
      else if (!next) toast({ title: `${r.site.slug} is all set up`, body: "What's left waits on production.", level: "success" });
      else toast({ title: `${r.site.slug}: ${next.name}`, body: next.fix ?? next.state ?? "", level: "info", timeout: 12000 });
    });
  }

  addNote(cx) {
    const r = this.row();
    const note = this.note.value().trim();
    if (!r || !note) return;
    const k = `${r.fleet.key}/${r.site.slug}`;
    cx.spawn(async (cx) => {
      const res = await exec(this.exe, [...r.fleet.args, "notes", r.site.slug, note], { cwd: home(), timeout: 30000 }).catch((e) => ({ code: 1, stdout: "", stderr: String(e) }));
      if (res.code === 0) {
        this.note.set_value("");
        delete this.notes[k];
      } else toast({ title: `Couldn't add the note to ${r.site.slug}`, body: lastLine(res), level: "error" });
      cx.notify();
    });
  }

  // act runs an action on a row, unless it can't run now (then it says why).
  act(a, row, cx) {
    if (!row || !this.exe) return false;
    const off = a.off?.(row) ?? "";
    if (off) { toast({ title: `${titleOf(a, row)}: not now`, body: off, level: "info", timeout: 4000 }); return true; }
    a.run(this, row, cx);
    return true;
  }

  move(by, cx) {
    const rows = this.rows();
    if (!rows.length) return;
    let i = rows.findIndex((r) => r.key === this.sel);
    i = Math.min(rows.length - 1, Math.max(0, (i < 0 ? 0 : i) + by));
    this.sel = rows[i].key;
    this.scroll.scroll_to_item(this.itemIndex(this.sel));
    cx.notify();
  }

  // itemIndex is the row's position among the list's direct children (each
  // fleet's header counts one).
  itemIndex(key) {
    let n = 0;
    for (const f of this.fleets) {
      n++;
      for (const r of rowsOf(f)) {
        if (r.key === key) return n;
        n++;
      }
    }
    return 0;
  }

  key(e, cx) {
    if (this.typing) {
      if (e.key === "escape") {
        if (this.typing === "tags") this.tagging = null;
        if (this.typing === "skills") this.skillsFor = null;
        for (const s of [this.note, this.tags, this.skillFilter]) s.blur();
        this.handle.focus();
        cx.stop_propagation();
        cx.notify();
      }
      return;
    }
    const m = e.modifiers ?? {};
    if (m.control || m.platform || m.alt) return;
    const row = this.row();
    // What the key types ("B", ">" on any keyboard), else its name ("enter").
    const ch = e.key_char && e.key_char.length === 1 && e.key_char > " " ? e.key_char : e.key;
    switch (ch) {
      case "down": case "j": this.move(1, cx); break;
      case "up": case "k": this.move(-1, cx); break;
      case "enter": if (row) { this.open.has(row.key) ? this.open.delete(row.key) : this.open.add(row.key); cx.notify(); } break;
      default: {
        const a = BY_KEY.get(ch);
        if (!a || !this.act(a, row, cx)) return;
      }
    }
    cx.stop_propagation();
  }

  // ---- drawing ----

  render(cx) {
    const t = theme();
    if (this.stale && window()?.visible) { this.stale = false; this.load(cx, false); }
    if (!checking()) this.showShared(); // a site another copy or the desk asked to show
    const zoom = Number(settings()?.zoom) || 1;
    const w = this.width / zoom;
    const mode = !w || w < TABLE ? "cards" : w < WIDE ? "table" : "wide";
    const row = this.row();
    const list = v_flex().id("tf-list").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
      .children(this.fleets.flatMap((f) => [this.fleetHeader(f, mode, t), ...rowsOf(f).map((r) => this.card(r, mode, t, cx))]));
    const body = this.error ? this.message(this.error, t.blocked)
      : !this.fleets.length ? this.message(checking() ? "TAW Fleet" : this.loading ? "Reading the fleet…" : "No fleets.", t.dim)
      : mode === "wide" ? h_flex().flex_1().min_h(0).items_start()
          .child(v_flex().flex_1().min_w(0).h_full().child(this.columns(t)).child(list))
          .child(v_flex().id("tf-detail").w(380).flex_none().h_full().overflow_y_scrollbar().border_l(1).border_color(t.border).p(14).gap(12)
            .child(row ? this.details(row, t, cx) : div().text_color(t.dim).child("Pick a site.")))
      : v_flex().flex_1().min_h(0).when(mode === "table", (el) => el.child(this.columns(t))).child(list);
    return v_flex().id("root").on_size_change((size, cx) => { if (size.width !== this.width) { this.width = size.width; cx.notify(); } })
      .track_focus(this.handle).on_key_down((e, cx) => this.key(e, cx))
      .size_full().min_h(0).overflow_hidden().bg(t.surface).text_color(t.foreground).text_size(mode === "cards" ? 12.5 : 13)
      .child(this.header(mode, t))
      .child(body);
  }

  message(text, color) {
    return div().p(14).text_size(12.5).text_color(color).child(text);
  }

  header(mode, t) {
    const sites = this.fleets.reduce((n, f) => n + f.sites.length, 0);
    const running = this.fleets.reduce((n, f) => n + f.sites.filter((s) => s.status === "running").length, 0);
    const behind = this.rows().filter((r) => r.theme?.core?.behind).length;
    const facts = mode === "cards" ? [`${sites} sites`, `${running} running`]
      : [`⌂ ${sites} sites`, `● ${running} running`, ...(behind ? [`↑ ${behind} behind on taw/core`] : [])];
    return h_flex().h(mode === "cards" ? 34 : 40).flex_none().px(12).gap(10).items_center().border_b(1).border_color(t.border).bg(t.chrome)
      .child(div().flex_none().font_semibold().child("◆ TAW Fleet"))
      .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.muted).child(facts.join("  ·  ")))
      .child(div().flex_none().text_size(11.5).text_color(t.dim).child(this.loading ? "reading…" : this.updated ? ago(new Date(this.updated).toISOString()) : ""))
      .child(div().id("tf-refresh").flex_none().px(6).py(2).rounded(5).cursor_pointer().text_color(t.muted).hover((s) => s.bg(t.hover))
        .tooltip("Refresh: ask GitHub, production and BugSmash (L)")
        .on_click((_e, cx) => this.load(cx, true)).child("↻"));
  }

  fleetHeader(f, mode, t) {
    const folder = f.info.folder;
    const at = { fleet: f, site: null, theme: null };
    const fleetButton = (a, label) => this.button(`tf-${a.key}-${f.key}`, label, t, `${a.tip} (${a.key})`, (_e, cx) => this.act(a, at, cx));
    return h_flex().id(`tf-fleet-${f.key}`).flex_none().px(12).pt(12).pb(6).gap(6).items_center()
      .child(div().flex_none().font_semibold().text_color(t.foreground).child(`${f.mark ? f.mark + " " : ""}${f.name}`))
      .child(div().flex_1().min_w(0).truncate().text_size(11.5).text_color(f.error ? t.blocked : t.dim)
        .child(f.error ?? [`${f.sites.length} sites`, ...(mode !== "cards" && folder ? [tilde(folder)] : [])].join("  ·  ")))
      .when(mode !== "cards", (el) => el.child(fleetButton(BY_KEY.get("U"), "Update all")).child(fleetButton(BY_KEY.get("n"), "New site")))
      .when(Boolean(folder), (el) => el.child(this.button(`tf-claude-${f.key}`, "Claude", t, `Claude Code in the ${f.name} fleet's folder (>)`,
        (_e, cx) => this.claude(f, folder, "", "chat", "", cx))));
  }

  columns(t) {
    const col = (text, width) => div().w(width).flex_none().truncate().child(text);
    return h_flex().h(26).flex_none().px(12).gap(10).items_center().text_size(11).text_color(t.dim).border_b(1).border_color(t.border)
      .child(div().w(14).flex_none())
      .child(div().flex_1().min_w(0).child("SITE · THEME"))
      .child(col("TAW/CORE", 118)).child(col("LIVE", 36)).child(col("FB", 36)).child(col("GIT", 150));
  }

  // card is a site's row: two lines in a table, a card in a block.
  card(r, mode, t, cx) {
    const { site: s, theme: th, fleet: f } = r;
    const sel = r.key === this.sel;
    const running = s.status === "running";
    const core = th?.core;
    const live = f.live[s.slug];
    const fb = f.feedback[s.slug];
    const finds = (f.findings[s.slug] ?? []).filter((x) => !th || !x.theme || x.theme === th.dir);
    const worst = finds.some((x) => x.severity === "error") ? t.blocked : finds.some((x) => x.severity === "warn") ? t.working : t.dim;
    const git = th?.git;
    const busy = this.busy[`${f.key}/${s.slug}`];
    const prs = prsOf(r).length;
    const branch = git ? `${git.detached ? "detached" : git.branch}${git.dirty ? ` ±${git.dirty}` : ""}${git.ahead ? ` ↑${git.ahead}` : ""}${git.behind ? ` ↓${git.behind}` : ""}` : "—";
    const coreText = core?.installed ? `${short(core.installed)}${core.behind && core.latest ? ` ▲ ${short(core.latest)}` : ""}` : "—";
    const liveDot = !live ? div().text_color(t.dim).child("—")
      : div().text_color(live.reachable && live.verified ? t.done : live.error ? t.blocked : t.working).tooltip(live.error || live.url).child("●");
    const fbText = !fb ? div().text_color(t.dim).child("—")
      : div().text_color(fb.error ? t.blocked : fb.open ? t.working : t.dim).tooltip(fb.error || fb.project || "").child(fb.error ? "!" : String(fb.open));
    const dot = div().w(14).flex_none().text_color(busy ? t.working : running ? t.done : t.dim).child(busy ? "◌" : running ? "●" : "○");
    const name = div().flex_1().min_w(0).truncate().font_medium().child(s.slug);
    const sub = busy ?? (th ? `${th.dir}${th.symlink ? " ↗" : ""}  ${th.kind ?? ""}` : "no TAW theme");
    const base = v_flex().id(`tf-row-${r.key}`).flex_none().mx(6).px(6).py(5).gap(2).rounded(7).cursor_pointer()
      .when(sel, (el) => el.bg(t.selected)).when(!sel, (el) => el.hover((st) => st.bg(t.hover)))
      .on_click((e, cx) => {
        this.sel = r.key;
        if (mode === "cards" || e.click_count === 2) this.open.has(r.key) ? this.open.delete(r.key) : this.open.add(r.key);
        this.handle.focus();
        cx.notify();
      });
    if (mode === "cards") {
      const badges = h_flex().flex_none().gap(8).items_center().text_size(11.5)
        .when(Boolean(core?.behind), (el) => el.child(div().text_color(t.working).tooltip(`taw/core ${coreText}`).child("▲")))
        .when(prs > 0, (el) => el.child(div().text_color(t.working).tooltip(`${prs} open pull request${prs === 1 ? "" : "s"}`).child(`⇡${prs}`)))
        .when(finds.length > 0, (el) => el.child(div().text_color(worst).tooltip(`${finds.length} findings`).child(`⚑${finds.length}`)))
        .when(Boolean(fb?.open), (el) => el.child(div().text_color(t.working).tooltip("open client comments").child(`✉${fb.open}`)))
        .when(Boolean(live), (el) => el.child(liveDot));
      return base
        .child(h_flex().gap(6).items_center().child(dot).child(name).child(badges))
        .child(h_flex().pl(20).gap(6).text_size(11.5).text_color(busy ? t.working : t.dim).child(div().flex_1().min_w(0).truncate().child(busy ?? `${sub} · ${coreText} · ${branch}`)))
        .when(this.open.has(r.key), (el) => el.child(div().pl(20).pt(6).child(this.details(r, t, cx, true))));
    }
    const cell = (el, width) => el.w(width).flex_none().truncate();
    return base
      .child(h_flex().gap(10).items_center().child(dot).child(name)
        .child(cell(div().text_color(core?.behind ? t.working : t.foreground).child(coreText), 118))
        .child(cell(liveDot, 36)).child(cell(fbText, 36))
        .child(cell(div().text_color(git?.dirty ? t.working : t.foreground).child(`${branch}${prs ? `  ⇡${prs}` : ""}`), 150)))
      .child(h_flex().gap(10).text_size(11.5).text_color(t.dim)
        .child(div().w(14).flex_none())
        .child(div().flex_1().min_w(0).truncate().text_color(busy ? t.working : t.dim).child(sub))
        .child(cell(div().text_color(worst).child(finds.length ? `⚑ ${finds.length}` : ""), 118))
        .child(cell(div(), 36))
        .child(cell(div().child(fb?.oldest_at ? ago(fb.oldest_at).replace(" ago", "") : ""), 36))
        .child(cell(div().child(git?.last_commit ? ago(git.last_commit) : ""), 150)))
      .when(mode === "table" && this.open.has(r.key), (el) => el.child(div().pl(24).pt(8).pb(4).child(this.details(r, t, cx, true))));
  }

  button(id, label, t, tip, onClick, off = "") {
    return div().id(id).flex_none().px(8).py(3).rounded(6).border_1().border_color(t.input).bg(t.raised)
      .text_size(11.5).text_color(off ? t.dim : t.foreground).tooltip(off ? `${tip}. Not now: ${off}` : tip)
      .when(!off, (el) => el.cursor_pointer().hover((s) => s.bg(t.hover)))
      .on_click((e, cx) => { cx.stop_propagation(); if (!off) onClick(e, cx); }).child(label);
  }

  // actionsOf: every action that acts on one site, in its group, with its
  // key; one that can't run now is dimmed and says why.
  actionsOf(r, t) {
    const id = (x) => `tf-act-${x}-${r.key}`;
    return GROUPS.filter((g) => g !== "App").map((g) => v_flex().gap(4)
      .child(div().text_size(10.5).text_color(t.dim).child(g))
      .child(h_flex().gap(5).flex_wrap().children(ACTIONS.filter((a) => a.group === g && !a.fleet).map((a, i) => {
        const label = titleOf(a, r);
        return this.button(id(a.key || `${g}-${i}`), a.key ? `${label}  ${a.key}` : label, t, a.tip, (_e, cx) => this.act(a, r, cx), a.off?.(r) ?? "");
      }))));
  }

  // details: the site, its theme, production, feedback, findings and notes,
  // with everything that can be done from here.
  details(r, t, cx, inline = false) {
    const { site: s, theme: th, fleet: f } = r;
    const id = (x) => `tf-${x}-${r.key}`;
    const section = (title) => div().pt(4).text_size(11).font_semibold().text_color(t.dim).child(title);
    const line = (label, value, color) => h_flex().gap(8).text_size(12)
      .child(div().w(70).flex_none().text_color(t.dim).child(label))
      .child(div().flex_1().min_w(0).truncate().text_color(color ?? t.foreground).child(value || "—"));
    const live = f.live[s.slug];
    const fb = f.feedback[s.slug];
    const finds = (f.findings[s.slug] ?? []).filter((x) => !th || !x.theme || x.theme === th.dir);
    const notes = this.notesFor(r, cx);
    const git = th?.git;
    const prs = prsOf(r);
    const busy = this.busy[`${f.key}/${s.slug}`];
    const quick = h_flex().gap(6).flex_wrap()
      .child(this.button(id("claude"), "Claude here", t, "Claude Code in this theme's folder (c)", (_e, cx) => this.act(BY_KEY.get("c"), r, cx)))
      .child(this.button(id("editor"), "Editor", t, "Open the theme in your editor (e)", (_e, cx) => this.act(BY_KEY.get("e"), r, cx)))
      .when(Boolean(git?.repo), (el) => el.child(this.button(id("repo"), "Repo", t, "The repository on GitHub (g)", (_e, cx) => this.act(BY_KEY.get("g"), r, cx))))
      .child(this.button(id("site"), "Site", t, `${s.url} in your browser (b)`, (_e, cx) => this.act(BY_KEY.get("b"), r, cx)));
    return v_flex().gap(6).min_w(0)
      .when(!inline, (el) => el.child(div().text_size(14).font_semibold().truncate().child(s.name || s.slug)))
      .child(quick)
      .when(Boolean(busy), (el) => el.child(div().text_size(12).text_color(t.working).child(`◌ ${busy}`)))
      .when(this.skillsFor === r.key && Boolean(this.skillFilter), (el) => el.child(this.skillsPanel(r, t)))
      .child(section("⌂ LOCAL"))
      .child(line("site", `${s.url ?? ""}  ${s.status ?? ""}`, s.status === "running" ? t.done : t.muted))
      .child(line("folder", tilde(s.path)))
      .child(line("PHP", s.php_version))
      .child(h_flex().id(id("tags")).gap(8).text_size(12).cursor_pointer().on_click((_e, cx) => this.tagsFocus(r, cx)).tooltip("Edit the tags (T)")
        .child(div().w(70).flex_none().text_color(t.dim).child("tags"))
        .child(div().flex_1().min_w(0).truncate().text_color(s.tags?.length ? t.foreground : t.dim).child(s.tags?.length ? s.tags.map((x) => `#${x}`).join(" ") : "none (T adds some)")))
      .when(this.tagging === r.key && Boolean(this.tags), (el) => el
        .child(Input.new(this.tags).h(30).px(8).rounded(7).border_1().border_color(this.typing === "tags" ? t.accent : t.input).bg(t.background).text_size(12).text_color(t.foreground))
        .child(h_flex().gap(5).flex_wrap().children(this.fleetTags(f).filter((x) => !this.tags.value().split(/[\s,]+/).includes(x)).map((x) =>
          this.button(id(`tag-${x}`), `+ ${x}`, t, `Add ${x}`, (_e, cx) => {
            const v = this.tags.value().trim();
            this.tags.set_value(v ? `${v} ${x}` : x);
            this.tags.focus();
            cx.notify();
          })))))
      .when(Boolean(th), (el) => el
        .child(section("◧ THEME"))
        .child(line("theme", `${th.dir}  ${th.kind ?? ""}`))
        .child(line("taw/core", `${short(th.core?.installed)}${th.core?.behind ? `  ▲ ${short(th.core.latest)}` : "  (latest)"}`, th.core?.behind ? t.working : null))
        .child(line("git", git ? `${git.branch ?? "detached"}${git.dirty ? `  ±${git.dirty}` : ""}${git.upstream ? `  tracking ${git.upstream}` : "  no upstream"}` : ""))
        .child(line("repo", git?.repo ? `${git.repo.host}/${git.repo.owner}/${git.repo.name}` : ""))
        .child(line("commit", git?.last_commit ? `last ${ago(git.last_commit)}` : ""))
        .children(prs.map((pr, i) => h_flex().id(id(`pr-${i}`)).gap(8).text_size(12)
          .child(div().w(70).flex_none().text_color(t.dim).child(i ? "" : "pull req."))
          .child(div().flex_1().min_w(0).truncate().text_color(pr.checks === "failing" ? t.blocked : t.working).tooltip(pr.url).child(`#${pr.number} ${pr.title}  (${pr.checks})`)))))
      .child(section("◎ LIVE"))
      .child(live ? line("production", `${live.url}  ${live.error ? live.error : live.verified ? "verified" : live.reachable ? "not verified" : ""}`,
          live.error ? t.blocked : live.verified ? t.done : t.working) : line("production", "none set"))
      .when(Boolean(live && !live.error), (el) => el.child(line("versions", [live.wp_version && `WordPress ${live.wp_version}`, live.php_version && `PHP ${live.php_version}`, live.taw_core_version && `taw/core ${live.taw_core_version}`].filter(Boolean).join("  ·  "))))
      .when(Boolean(live?.checked_at), (el) => el.child(line("checked", ago(live.checked_at))))
      .child(section("✉ FEEDBACK"))
      .child(fb ? line("comments", fb.error ? fb.error : `${fb.open} open${fb.oldest_at ? `, the oldest ${ago(fb.oldest_at)}` : ""}`, fb.error ? t.blocked : fb.open ? t.working : null)
        : line("comments", "no BugSmash project"))
      .when(finds.length > 0, (el) => el.child(section("⚑ FINDINGS")).children(finds.map((x, i) => v_flex().id(id(`find-${i}`)).gap(1).text_size(12)
        .child(h_flex().gap(6).child(div().flex_none().text_color(x.severity === "error" ? t.blocked : x.severity === "warn" ? t.working : t.dim).child(x.severity === "info" ? "•" : "▲"))
          .child(div().flex_1().min_w(0).child(x.message)))
        .when(Boolean(x.fix), (el) => el.child(div().pl(14).text_color(t.dim).child(`→ ${x.fix}`))))))
      .child(section("✎ NOTES"))
      .when(r.key === this.sel && Boolean(this.note), (el) => el.child(Input.new(this.note).h(30).px(8).rounded(7).border_1()
        .border_color(this.typing === "note" ? t.accent : t.input).bg(t.background).text_size(12).text_color(t.foreground)))
      .children(notes.error ? [div().text_size(12).text_color(t.blocked).child(notes.error)]
        : notes.list.length ? notes.list.slice(0, 5).map((n, i) => v_flex().id(id(`note-${i}`)).text_size(12)
            .child(div().text_color(t.dim).child(`${ago(n.at)} · ${n.by}`)).child(div().child(n.text)))
        : [div().text_size(12).text_color(t.dim).child(notes.loading ? "…" : "No notes.")])
      .child(section("▸ ACTIONS"))
      .children(this.actionsOf(r, t));
  }

  // skillsPanel is a: the theme's skills, then the fleet's, found by typing.
  skillsPanel(r, t) {
    const id = (x) => `tf-sk-${x}-${r.key}`;
    const got = this.skillLists[r.key] ?? { loading: true, list: [] };
    const list = this.skillsMatching(r);
    return v_flex().gap(6).p(8).rounded(8).border_1().border_color(t.accent)
      .child(h_flex().gap(8).items_center()
        .child(div().flex_1().text_size(11).font_semibold().text_color(t.dim).child("✦ ASK CLAUDE: PICK A SKILL"))
        .child(div().id(id("close")).flex_none().px(5).rounded(4).cursor_pointer().text_color(t.muted).hover((s) => s.bg(t.hover)).tooltip("Close (esc)")
          .on_click((_e, cx) => { this.skillsFor = null; this.skillFilter.blur(); this.handle.focus(); cx.notify(); }).child("×")))
      .child(Input.new(this.skillFilter).h(30).px(8).rounded(7).border_1().border_color(this.typing === "skills" ? t.accent : t.input).bg(t.background).text_size(12).text_color(t.foreground))
      .children(got.error ? [div().text_size(12).text_color(t.blocked).child(got.error)]
        : got.loading ? [div().text_size(12).text_color(t.dim).child("Reading its skills…")]
        : !list.length ? [div().text_size(12).text_color(t.dim).child(got.list.length ? "No skill matches." : "No skills in .claude/skills/ yet: S syncs a classic theme's scaffold.")]
        : list.slice(0, 40).map((sk, i) => h_flex().id(id(`s-${i}`)).gap(8).px(6).py(3).rounded(5).cursor_pointer().text_size(12)
          .when(i === 0, (el) => el.bg(t.hover)).hover((s) => s.bg(t.hover)).tooltip(sk.description || sk.name)
          .on_click((_e, cx) => this.runSkill(r, sk, cx))
          .child(div().flex_none().font_medium().child(sk.name))
          .child(div().flex_none().text_color(t.dim).child(sk.owner === "taw-fleet" ? "fleet" : sk.owner === "site" ? "this site's" : ""))
          .child(div().flex_1().min_w(0).truncate().text_color(t.dim).child(sk.description ?? ""))));
  }
}
