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

No key is ever in an output. One exception holds a password: `create --json` prints the new Local
site's WordPress admin password (`--no-password` leaves it out).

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
| `restore <site>` | `site`, `keep`, `folder`, `points` |
| `live [site]` | `production`: by site folder |
| `comments [site]` | `comments`: by site folder |
| `comments projects` | `projects` |
| `deploy profiles` | `profiles` |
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

## History

- **Schema 1** (taw-fleet v2.0.0): every output got `schema` and `fleet`. Outputs that were a bare
  list or a map by site moved under a key: `live` → `production`, `comments` → `comments`,
  `comments projects` → `projects`, `deploy profiles` → `profiles`, `publish history` →
  `published`, `ready` → `themes`, `inspect` → `inspect`. Before v2.0.0 there was no `schema`
  field.
