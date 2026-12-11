// taw-fleet: the TAW Fleet dashboard, as a Herdr mod. It ships with taw-fleet
// (`taw-fleet herdr install`) and reads only taw-fleet's own --json output
// (schema 1, docs/json-contract.md in taw-fleet): every fleet on this Mac, a
// section each, its sites as the terminal dashboard shows them. Every read and
// action for a fleet runs taw-fleet with that fleet's args, so one fleet's
// settings never reach another's commands. Claude Code starts as `claude` from
// PATH in the theme's (or fleet's) folder, so the account follows the folder.
// Works as a full pane and as a 280–480 px block. Colors come from theme().
import { View, div } from "gpui-kit";
import { v_flex, h_flex, ScrollHandle } from "gpui-base";
import { exec, hc, run, theme, notify, nextCommand, checking, terminals, readTextFile, appHome, home, settings, window } from "herdr";

const SCHEMA = 1;                 // the taw-fleet --json contract this mod reads
const REFRESH_MS = 5 * 60 * 1000; // a scan reads every theme's git: gently
const WIDE = 980;                 // a details column beside the list
const TABLE = 560;                // columns; narrower is a block's cards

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

// tf runs taw-fleet and returns its JSON, after checking the schema.
async function tf(exe, args, timeout = 120000) {
  const r = await exec(exe, args, { cwd: home(), timeout });
  if (r.code !== 0) {
    const line = (r.stderr || r.stdout || "").trim().split("\n").pop() || `taw-fleet exited ${r.code}`;
    throw new Error(line.replace(/^taw-fleet: /, ""));
  }
  let out;
  try { out = JSON.parse(r.stdout); } catch (_) { throw new Error("taw-fleet's answer wasn't JSON"); }
  if (out?.schema !== SCHEMA) {
    throw new SchemaError(`This view reads taw-fleet's JSON schema ${SCHEMA}; this taw-fleet printed ${out?.schema ?? "none"}. ` +
      "Update both: brew upgrade --cask taw-fleet, then taw-fleet herdr install.");
  }
  return out;
}

const quiet = (p, empty) => p.catch((e) => { if (e instanceof SchemaError) throw e; return empty; });

// ---- small helpers -----------------------------------------------------

function ago(at) {
  const t = Date.parse(at ?? "");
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

// ---- the view ----------------------------------------------------------

export default class TawFleet extends View {
  init(_props, cx) {
    this.fleets = [];      // [{key, name, mark, info, args, sites, findings, live, feedback, error}]
    this.error = null;     // what stops the whole view (schema, no taw-fleet)
    this.loading = false;
    this.sel = null;       // a row's key
    this.open = new Set(); // rows showing their details (cards)
    this.notes = {};       // site key → {at, list, error}
    this.width = 0;
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    if (checking()) return;
    cx.spawn(async (cx) => {
      this.exe = await installed();
      this.load(cx, false);
    });
    cx.timer.every(REFRESH_MS, (cx) => {
      if (window()?.visible === false) { this.stale = true; return; }
      this.load(cx, false);
    });
    cx.spawn(async (cx) => {
      for (;;) {
        const c = await nextCommand();
        if (c === "focus") this.handle.focus();
        else if (c === "refresh") this.load(cx, true);
        cx.notify();
      }
    });
  }

  // load reads every fleet: fresh asks GitHub, production and BugSmash;
  // otherwise taw-fleet's caches answer.
  load(cx, fresh) {
    if (this.loading || !this.exe) return;
    this.loading = true;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const list = (await tf(this.exe, ["fleets", "--json"], 30000)).fleets ?? [];
        const offline = fresh ? [] : ["--offline"];
        const fleets = await Promise.all(list.map(async (info) => {
          const args = info.args ?? [];
          const f = { key: info.default ? "default" : info.name, name: info.name, mark: info.mark ?? "", info, args, sites: [], findings: {}, live: {}, feedback: {} };
          try {
            const sites = await tf(this.exe, [...args, "list", "--json", ...offline]);
            f.name = sites.fleet ?? f.name;
            f.sites = sites.sites ?? [];
            f.scannedAt = sites.scanned_at;
            f.latest = sites.latest ?? {};
            const [doc, live, fb] = await Promise.all([
              quiet(tf(this.exe, [...args, "doctor", "--json", "--offline"]), {}),
              quiet(tf(this.exe, [...args, "live", "--json", ...offline], 60000), {}),
              quiet(tf(this.exe, [...args, "comments", "--json", ...offline], 60000), {}),
            ]);
            for (const x of doc.findings ?? []) (f.findings[x.site] ??= []).push(x);
            f.live = live.production ?? {};
            f.feedback = fb.comments ?? {};
          } catch (e) {
            if (e instanceof SchemaError) throw e;
            f.error = String(e.message ?? e);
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
      } catch (e) {
        this.error = String(e.message ?? e);
      } finally {
        this.loading = false;
        cx.notify();
      }
    });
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
        this.notes[k] = { at: Date.now(), list: [], error: String(e.message ?? e) };
      }
      cx.notify();
    });
    return this.notes[k];
  }

  // ---- actions (phase a: open things; nothing changes a site) ----

  // claude opens Claude Code in a new Herdr tab in folder and labels its
  // terminal role=fleet-chat site=<site> fleet=<fleet>. A fleet other than
  // the default keeps its settings for any taw-fleet Claude runs.
  claude(fleet, folder, site, cx) {
    if (!folder) return;
    const argv = fleet.info.default ? ["claude"] : ["env", `TAW_FLEET_CONFIG=${fleet.info.settings}`, "claude"];
    const before = new Set(terminals().map((t) => t.address));
    run("tab.new", { name: site ? `claude ${site}` : `claude ${fleet.name}`, folder, argv, focus: true });
    const labels = ["role=fleet-chat", ...(site ? [`site=${site}`] : []), `fleet=${fleet.name}`];
    cx.spawn(async (cx) => {
      for (let i = 0; i < 15; i++) {
        await cx.sleep(200);
        const fresh = terminals().filter((t) => !before.has(t.address) && t.state === "live");
        const mine = fresh.length === 1 ? fresh : fresh.filter((t) => JSON.stringify(t.argv) === JSON.stringify(argv));
        if (mine.length === 1) {
          await hc(["label", mine[0].address, ...labels]).catch(() => {});
          return;
        }
      }
    });
  }

  // openWith runs `taw-fleet open <site> <flag>` on the row's fleet.
  openWith(row, flag, cx) {
    const args = [...row.fleet.args, "open", row.site.slug, flag, ...(row.theme ? ["--theme", row.theme.dir] : [])];
    cx.spawn(async () => {
      const r = await exec(this.exe, args, { cwd: home(), timeout: 30000 }).catch((e) => ({ code: 1, stdout: "", stderr: String(e) }));
      if (r.code !== 0) {
        notify({ title: `Couldn't open ${row.site.slug}`, body: (r.stderr || r.stdout || "").trim().split("\n").pop(), level: "error" });
      }
    });
  }

  act(key, row, cx) {
    if (!row) return false;
    switch (key) {
      case "c": this.claude(row.fleet, row.theme?.real_path ?? row.site.path, row.site.slug, cx); return true;
      case "e": this.openWith(row, "--editor", cx); return true;
      case "g": if (row.theme?.git?.repo) { this.openWith(row, "--github", cx); return true; } return false;
      case "o": this.openWith(row, "--browser", cx); return true;
    }
    return false;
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
    const row = this.row();
    switch (e.key) {
      case "down": case "j": this.move(1, cx); break;
      case "up": case "k": this.move(-1, cx); break;
      case "enter": if (row) { this.open.has(row.key) ? this.open.delete(row.key) : this.open.add(row.key); cx.notify(); } break;
      case "r": this.load(cx, true); break;
      default: if (!this.act(e.key, row, cx)) return;
    }
    cx.stop_propagation();
  }

  // ---- drawing ----

  render(cx) {
    const t = theme();
    if (this.stale && window()?.visible) { this.stale = false; this.load(cx, false); }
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
        .tooltip("Refresh: ask GitHub, production and BugSmash (r)")
        .on_click((_e, cx) => this.load(cx, true)).child("↻"));
  }

  fleetHeader(f, mode, t) {
    const folder = f.info.folder;
    return h_flex().id(`tf-fleet-${f.key}`).flex_none().px(12).pt(12).pb(6).gap(8).items_center()
      .child(div().flex_none().font_semibold().text_color(t.foreground).child(`${f.mark ? f.mark + " " : ""}${f.name}`))
      .child(div().flex_1().min_w(0).truncate().text_size(11.5).text_color(f.error ? t.blocked : t.dim)
        .child(f.error ?? [`${f.sites.length} sites`, ...(mode !== "cards" && folder ? [tilde(folder)] : [])].join("  ·  ")))
      .when(Boolean(folder), (el) => el.child(this.button(`tf-claude-${f.key}`, "Claude", t, `Claude Code in the ${f.name} fleet's folder`,
        (_e, cx) => this.claude(f, folder, "", cx))));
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
    const branch = git ? `${git.detached ? "detached" : git.branch}${git.dirty ? ` ±${git.dirty}` : ""}${git.ahead ? ` ↑${git.ahead}` : ""}${git.behind ? ` ↓${git.behind}` : ""}` : "—";
    const coreText = core?.installed ? `${short(core.installed)}${core.behind && core.latest ? ` ▲ ${short(core.latest)}` : ""}` : "—";
    const liveDot = !live ? div().text_color(t.dim).child("—")
      : div().text_color(live.reachable && live.verified ? t.done : live.error ? t.blocked : t.working).tooltip(live.error || live.url).child("●");
    const fbText = !fb ? div().text_color(t.dim).child("—")
      : div().text_color(fb.error ? t.blocked : fb.open ? t.working : t.dim).tooltip(fb.error || fb.project || "").child(fb.error ? "!" : String(fb.open));
    const dot = div().w(14).flex_none().text_color(running ? t.done : t.dim).child(running ? "●" : "○");
    const name = div().flex_1().min_w(0).truncate().font_medium().child(s.slug);
    const sub = th ? `${th.dir}${th.symlink ? " ↗" : ""}  ${th.kind ?? ""}` : "no TAW theme";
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
        .when(finds.length > 0, (el) => el.child(div().text_color(worst).tooltip(`${finds.length} findings`).child(`⚑${finds.length}`)))
        .when(Boolean(fb?.open), (el) => el.child(div().text_color(t.working).tooltip("open client comments").child(`✉${fb.open}`)))
        .when(Boolean(live), (el) => el.child(liveDot));
      return base
        .child(h_flex().gap(6).items_center().child(dot).child(name).child(badges))
        .child(h_flex().pl(20).gap(6).text_size(11.5).text_color(t.dim).child(div().flex_1().min_w(0).truncate().child(`${sub} · ${coreText} · ${branch}`)))
        .when(this.open.has(r.key), (el) => el.child(div().pl(20).pt(6).child(this.details(r, t, cx, true))));
    }
    const cell = (el, width) => el.w(width).flex_none().truncate();
    return base
      .child(h_flex().gap(10).items_center().child(dot).child(name)
        .child(cell(div().text_color(core?.behind ? t.working : t.foreground).child(coreText), 118))
        .child(cell(liveDot, 36)).child(cell(fbText, 36))
        .child(cell(div().text_color(git?.dirty ? t.working : t.foreground).child(branch), 150)))
      .child(h_flex().gap(10).text_size(11.5).text_color(t.dim)
        .child(div().w(14).flex_none())
        .child(div().flex_1().min_w(0).truncate().child(sub))
        .child(cell(div().text_color(worst).child(finds.length ? `⚑ ${finds.length}` : ""), 118))
        .child(cell(div(), 36))
        .child(cell(div().child(fb?.oldest_at ? ago(fb.oldest_at).replace(" ago", "") : ""), 36))
        .child(cell(div().child(git?.last_commit ? ago(git.last_commit) : ""), 150)))
      .when(mode === "table" && this.open.has(r.key), (el) => el.child(div().pl(24).pt(8).pb(4).child(this.details(r, t, cx, true))));
  }

  button(id, label, t, tip, onClick) {
    return div().id(id).flex_none().px(8).py(3).rounded(6).border_1().border_color(t.input).bg(t.raised)
      .text_size(11.5).text_color(t.foreground).cursor_pointer().hover((s) => s.bg(t.hover)).tooltip(tip)
      .on_click((e, cx) => { cx.stop_propagation(); onClick(e, cx); }).child(label);
  }

  // details: the site, its theme, production, feedback, findings and notes,
  // with what can be opened from here.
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
    const actions = h_flex().gap(6).flex_wrap()
      .child(this.button(id("claude"), "Claude here", t, "Claude Code in this theme's folder (c)", (_e, cx) => this.act("c", r, cx)))
      .child(this.button(id("editor"), "Editor", t, "Open the theme in your editor (e)", (_e, cx) => this.act("e", r, cx)))
      .when(Boolean(git?.repo), (el) => el.child(this.button(id("repo"), "Repo", t, "The repository on GitHub (g)", (_e, cx) => this.act("g", r, cx))))
      .child(this.button(id("site"), "Site", t, `${s.url} in your browser (o)`, (_e, cx) => this.act("o", r, cx)));
    return v_flex().gap(6).min_w(0)
      .when(!inline, (el) => el.child(div().text_size(14).font_semibold().truncate().child(s.name || s.slug)))
      .child(actions)
      .child(section("⌂ LOCAL"))
      .child(line("site", `${s.url ?? ""}  ${s.status ?? ""}`, s.status === "running" ? t.done : t.muted))
      .child(line("folder", tilde(s.path)))
      .child(line("PHP", s.php_version))
      .when(Boolean(th), (el) => el
        .child(section("◧ THEME"))
        .child(line("theme", `${th.dir}  ${th.kind ?? ""}`))
        .child(line("taw/core", `${short(th.core?.installed)}${th.core?.behind ? `  ▲ ${short(th.core.latest)}` : "  (latest)"}`, th.core?.behind ? t.working : null))
        .child(line("git", git ? `${git.branch ?? "detached"}${git.dirty ? `  ±${git.dirty}` : ""}${git.upstream ? `  tracking ${git.upstream}` : "  no upstream"}` : ""))
        .child(line("repo", git?.repo ? `${git.repo.host}/${git.repo.owner}/${git.repo.name}` : ""))
        .child(line("commit", git?.last_commit ? `last ${ago(git.last_commit)}` : "")))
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
      .children(notes.error ? [div().text_size(12).text_color(t.blocked).child(notes.error)]
        : notes.list.length ? notes.list.slice(0, 5).map((n, i) => v_flex().id(id(`note-${i}`)).text_size(12)
            .child(div().text_color(t.dim).child(`${ago(n.at)} · ${n.by}`)).child(div().child(n.text)))
        : [div().text_size(12).text_color(t.dim).child(notes.loading ? "…" : "No notes.")]);
  }
}
