# The `--json` contract (schema 1)

Every taw-fleet command that takes `--json` prints **one JSON object** that starts with two fields:

```json
{
  "schema": 1,
  "fleet": "personal",
  …
}
```

- **`schema`** is the contract's version: an integer. It changes only for a breaking change (a field
  renamed or removed, a field's type changed, an output's shape changed). New fields can appear at any
  time without a change. **A reader refuses a schema it doesn't know**, with a message that says which
  taw-fleet it needs; it never guesses.
- **`fleet`** is the name of the fleet the output is about (`[fleet] name` in its settings;
  `default` when the default fleet's settings name none). An output never mixes fleets.

Keys are `snake_case`. Times are RFC 3339. Nothing in an output is colored. Errors aren't JSON: a
failed command prints one line on stderr (`taw-fleet: …`) and exits non-zero.

The MCP server's tools answer with the same JSON (each tool is the command in the table below).

No key or password is in an output, with one exception you ask for: `create --json --show-password`
adds the new Local site's WordPress admin password as `admin_password`. Without the flag the field is
absent, and stderr says how to set a password.

## Outputs

| Command | Its fields after `schema` and `fleet` |
|---|---|
| `fleets` | `fleets`: each fleet's `name`, `default`, `current`, `settings`, `args` (put them before a command to run it on that fleet: `["--fleet", name]`, `[]` for the current one); the current fleet's `mark`, `folder` and `herdr_space` (the Herdr space its tabs open in, by name), a linked fleet's `folder`. Only the current fleet's settings are read: another fleet's `name` is its file's name (`default` for the default fleet), and its own output's `fleet` is its real name |
| `list` | `sites`, `scanned_at`, `latest` (newest releases), `errors` (a source that failed) |
| `show <site>` | `site`, `findings`, `latest`, `notes` (newest first) |
| `doctor [site]` | `scanned_at`, `counts` (by severity), `findings` (each with `code`, `severity`, `fix`), `clean` (sites with nothing to report) |
| `prs` | `themes`: `site`, `theme`, `github` (pull requests with CI, the deploy) |
| `notes <site>` | `site`, `file`, `notes`; adding one: `site`, `file`, `note` |
| `ready [site]` | `themes`: `site`, `theme`, `steps` (the SETUP checklist) |
| `skills <site>` | `site`, `theme`, `skills`: `name`, `description`, `owner` (`taw`, `site`, or `taw-fleet` for a fleet skill, which runs in the fleet folder); `skills <site> <skill>` prints its first message (plain text) |
| `restore <site>` | `site`, `keep`, `folder`, `points` |
| `live [site]` | `production`: by site folder |
| `comments [site]` | `comments`: by site folder |
| `comments projects` | `projects` |
| `deploy profiles` | `profiles` |
| `rollout --plan` | `themes`: `site`, `theme`, `lane` (`safe`, `attention`, `current`, `excluded`), `action` (`update`, `merge`), `pull_request`, `head_sha`, `core`, `latest`, `production`, `superseded` (weekly PRs it replaces), `reasons`, `notes` |
| `publish history <site>` | `published` |
| `publish <site> --no-review` | the review (`site`, `production`, `groups` of records, `files`, …), or `nothing`; applied: `published`, `lines` |
| `launch-report <site>` | the report's data, and `report` (the saved page) |
| `report <site> --print` | one report; several: `reports` |
| `watch --once` | `first`, `events`, `problems` |
| `watch status` | `agent`, `every_seconds`, `checked_at`, `clickable`, `log`, `recent` |
| `sync <site>` | `taw_core`, `tier1`, `tier2`, `applied`, `errors`, `clean` |
| `update <site>`, `create` | the task's result |
| `inspect <site>` | `inspect`: `bin/taw inspect`'s own JSON, as taw/core prints it |

Every site in an output belongs to its fleet: a site another fleet holds is never listed, counted or
named (asking for one by name fails: "this site belongs to another fleet").

## Reading it for another fleet

`taw-fleet fleets --json` lists the fleets. To read one, put its `args` before the command:

```sh
taw-fleet --fleet acme-studio list --json
```

## Shared with Herdr's desk

The Herdr Integration (taw-fleet's Herdr mod) keeps two records in Herdr's shared state (`shared` / `setShared`), and
other mods (the desk) may read and write them. Their names, shapes and meanings stay as below; a
change is announced first and noted in the History.

**`taw-fleet.alerts`**: who toasts watch's alerts, and what was told.

| Field | Meaning |
|---|---|
| `lead` | who posts the toasts: a mod copy's id, or another name (the desk uses `"desk"`); `null` = nobody |
| `beat` | when the leader last checked (ms since the epoch; a value in seconds is read as such). A mod copy takes over when it's older than 3 minutes, and only claims on that check: it toasts from its next one, if the lead is still its own. A copy that closes as leader sets `lead: null, beat: 0` |
| `seen` | by fleet key (`"default"` for the default fleet, else its name): the newest alert's `at` already told (ms). The first read of a fleet only sets it |

Toasts follow the same rules wherever they're posted: an alert newer than `seen` and at most 15
minutes old; more than 4 at once become the newest 3 and one "N more"; the title is
`<mark> <fleet> · <title> · <site name>`; the level by kind (`deploy.failed`, `ci.failed`,
`production.down` error; `production.unverified` warning; `production.up`, `pr.ready`,
`report.ready` success; others info); `icon: "mods/taw-fleet/icon.svg"`.

**`taw-fleet.show`**: show a site in an open dashboard.

| Field | Meaning |
|---|---|
| `fleet` | the fleet's key (`"default"`, else its name) |
| `site` | the site's folder |
| `theme` | the theme folder, or `""` for the site's first |
| `at` | when it was asked (ms): each dashboard shows a request once, when `at` is newer than the last it showed |

To show a site (a toast's click):
1. `setShared("taw-fleet.show", {fleet, site, theme, at: Date.now()})`;
2. if a dashboard tab is open (a pane in `panes()` with `mod: "taw-fleet"`): bring it forward
   (`space.select` its space, `tab.select` its tab, `pane.focus` its pane) and
   `run("taw-fleet.show")`. A shown dashboard selects the site and opens its details at once; one
   coming into view does it when it draws;
3. else `tab.new {mod: "taw-fleet", name: "TAW Fleet", space, props: {fleet, site, theme, stay: true}}`:
   the new dashboard opens on the site.

There is only ever one dashboard tab. Where a caller can't see Herdr's panes (a toast's action is
one command; taw-fleet itself, for a Mac notification's click; the palette), it opens a **router
tab** instead: `tab.new {mod: "taw-fleet", name, props: {route: true, tab: name, fleet?, site?,
theme?, space?}}`, where `name` starts with `TAW Fleet ·` and is unique (the router finds its own tab
by it; `space` is the fleet's `herdr_space`, by name). The router does steps 1 and 2 and closes
itself; with no dashboard open it becomes the dashboard (renamed `TAW Fleet`), moving to `space` (or
the current fleet's `herdr_space`) when it opened elsewhere. It never closes the last tab of a space.

## History

- **Schema 1** (taw-fleet v2.0.0): every output got `schema` and `fleet`. Outputs that were a bare
  list or a map by site moved under a key: `live` → `production`, `comments` → `comments`,
  `comments projects` → `projects`, `deploy profiles` → `profiles`, `publish history` →
  `published`, `ready` → `themes`, `inspect` → `inspect`. Before v2.0.0 there was no `schema`
  field. `create` stopped including `admin_password` unless `--show-password` asks for it.
