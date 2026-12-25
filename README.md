<a id="top"></a>

<p align="center">
  <img src="packaging/branding/gniza-logo.svg" alt="Gniza — Backup. Restore. Repeat." width="400" height="96">
</p>

<p align="center">
  <b>Per-account server backups on <a href="https://restic.net/">restic</a>, for cPanel/WHM, DirectAdmin and servers with no panel.</b><br>
  Deduplicated, encrypted, scheduled, and restorable by the people who need them back.
</p>

<p align="center">
  <a href="https://github.com/shukiv/gniza/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/shukiv/gniza?label=release&color=F47216"></a>
  <a href="https://github.com/shukiv/gniza/actions/workflows/release.yml"><img alt="Release build" src="https://img.shields.io/github/actions/workflow/status/shukiv/gniza/release.yml?label=build"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/shukiv/gniza"></a>
  <a href="https://restic.net/"><img alt="Built on restic" src="https://img.shields.io/badge/built%20on-restic-0c6cd9"></a>
  <a href="docs/README.md"><img alt="Runs on cPanel/WHM, DirectAdmin and plain servers" src="https://img.shields.io/badge/runs%20on-cPanel%20%7C%20DirectAdmin%20%7C%20plain%20server-555"></a>
  <a href="https://translate.jabali-panel.com/engage/gniza/"><img alt="Translation status" src="https://translate.jabali-panel.com/widget/gniza/svg-badge.svg"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/License-AGPL--3.0-blue"></a>
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#features">Features</a> ·
  <a href="#the-terminal-interface">Terminal</a> ·
  <a href="docs/README.md">Docs</a> ·
  <a href="#status">Status</a> ·
  <a href="#contributing">Contributing</a> ·
  <a href="https://gniza.app">gniza.app</a>
</p>

<!-- A gniza is the room a text is kept in rather than destroyed. "gniza" is
     also the name of the binaries, the service, the directories and the Go
     module. Three things kept the old name on purpose — the release
     tarball, the directory inside it and the first word of SHA256SUMS —
     because servers running a release from before the rename ask for
     exactly those; see internal/update/install.go. -->

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/web-sources-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/images/web-sources-light.png">
    <img src="docs/images/web-sources-light.png" alt="The Sources page in the browser: six folders, each with its last run, size and backups, and buttons to back up, download, open or remove it" width="900">
  </picture>
  <br>
  <sub>The browser interface, in your GitHub theme. Taken on a demo server with made-up sites.</sub>
</p>

## Why Gniza

- **One account, one backup.** Every cPanel or DirectAdmin account, or every
  folder, database and container you choose on a plain server, is its own
  backup, with its own history and its own restore.
- **restic underneath.** Backups are deduplicated and encrypted. Gniza reads
  each account's files where they lie, so a second night stores only what
  changed, never a fresh compressed archive.
- **Restores that leave the live account alone.** A restore rebuilds the
  account and leaves the result for you rather than overwriting anything,
  unless you ask for that. On cPanel and DirectAdmin, rehearsals rebuild
  backups in scratch space to prove they can be restored.
- **It tells you what is not covered.** The overview counts what each
  schedule promised: overdue, partial, failed and unscheduled accounts, and
  any destination missing a copy.

<details>
<summary><b>Contents</b></summary>

- [Why Gniza](#why-gniza)
- [Features](#features)
- [Install](#install)
- [The first ten minutes](#the-first-ten-minutes)
- [The terminal interface](#the-terminal-interface)
- [What each panel gets](#what-each-panel-gets)
- [Keeping it current](#keeping-it-current)
- [Removing it](#removing-it)
- [How it works](#how-it-works)
- [Status](#status)
- [Documentation](#documentation)
- [Translations](#translations)
- [Contributing](#contributing)
- [License](#license)

</details>

## Features

| | |
|---|---|
| **Three kinds of server** | cPanel/WHM, DirectAdmin, and Linux servers with no panel: LAMP boxes, docker or podman hosts. The scheduler, the repositories and the restore machinery do not care which ([ADR 19](docs/adr/0019-the-panel-behind-an-interface.md)). |
| **Four destinations** | SFTP, S3, a restic REST server or a local disk. Each is tested and initialised before it is saved. |
| **Schedules and retention** | Cron schedules with daily, weekly and monthly retention. **Repair copies** runs the schedule that closes the most gaps the overview finds. |
| **Restore what you need** | A whole account, a deleted account, or named files. On cPanel also single databases, mail, cron, domains, DNS and SSL. |
| **Customer self-service** | A cPanel tile and a DirectAdmin page where account holders see their own restore points. |
| **Panel hooks** | An account created, suspended or removed in the panel is handled the moment it happens. |
| **Partial is not failed** | A database that will not dump no longer costs the account its backup. What was left out is named on the row and in the notification, and nothing that deletes an account acts on that backup ([ADR 17](docs/adr/0017-a-backup-carries-on-past-a-database-it-cannot-dump.md)). |
| **Rehearsals** | On cPanel and DirectAdmin, the newest backup of an account is rebuilt in scratch space at night, one account at a time, and never in the way of a backup. |
| **Notifications** | SMTP, ntfy, Telegram or a webhook. |
| **Two interfaces** | The panel plugin in the browser, and `gniza-agent -tui` over SSH. Every page also answers as JSON, for scripts. |
| **Signed updates** | Every page says when a newer release exists, and one button installs it. Nothing the release key did not sign is unpacked. |
| **Secrets kept out of sight** | Credentials are encrypted at rest and never put on a command line. The admin interface is a unix socket that only the panel's administrator reaches. |
| **Bug reports you read first** | The bug icon builds a report with passwords, keys and tokens removed, and opens a GitHub issue you check before sending. The server never sends it itself. |

## Install

On the server, as root:

```bash
curl -fsSL https://github.com/shukiv/gniza/releases/latest/download/get.sh | sh
```

That fetches the newest release and checks it against the signed checksums
published beside it. It then runs the installer for the server it is on:
`/usr/local/cpanel` means the WHM plugin, `/usr/local/directadmin` the
DirectAdmin plugin, and neither means the plain package. `get.sh` carries the
public half of the release key, and either check failing stops the install
before anything is unpacked. `GNIZA_VERSION=v1.2.3` pins a release;
`GNIZA_TARBALL=/path` installs one already on the machine, unverified.

<details>
<summary>Read the script before a root shell runs it</summary>

```bash
curl -fsSLO https://github.com/shukiv/gniza/releases/latest/download/get.sh
curl -fsSLO https://github.com/shukiv/gniza/releases/latest/download/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
less get.sh
sh get.sh
```

</details>

The installer installs restic if the server has none: the version Gniza is
built against, checked against restic's own checksum. It installs the service
and registers the panel's account hooks. Running it again upgrades in place.
Then:

| Server | Where the interface is |
|---|---|
| cPanel/WHM | WHM sidebar, **Plugins → Gniza Backups**. Customers get a tile in cPanel with their own restore points. |
| DirectAdmin | **Admin Tools → Gniza**, in the Evolution skin. |
| No panel | `gniza-agent -tui` as root, or a browser at the address the installer asks about, behind a password. Nothing is backed up until chosen: folders, MySQL and PostgreSQL databases, docker and podman containers. |

> [!IMPORTANT]
> Destination credentials are encrypted with `/etc/gniza/master.key`.
> **Copy that file somewhere that is not this server.** Without it, a rebuilt
> machine cannot read its own stored credentials, and cannot reach the
> backups it wrote.

## The first ten minutes

1. **Destinations → Add a destination.** Gniza tests the connection and
   initialises the repository before saving anything.
2. **Write down the recovery key.** It is shown once. Without it those
   backups cannot be read, by Gniza or by anyone.
3. **Schedules → Add a schedule.** Nightly, every account, the retention you
   want.
4. **Accounts → Back up now** on one account, to watch a real run finish
   rather than find out at 02:00.
5. **Overview** should then read *All n accounts are covered.*

The [getting started guide](docs/guide/getting-started.md) walks through each
step.

## The terminal interface

```bash
gniza-agent -tui              # follows the terminal's background
gniza-agent -tui -theme light # or dark
```

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-overview-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="docs/images/tui-overview-light.png">
    <img src="docs/images/tui-overview-dark.png" alt="The terminal interface's overview: all six accounts covered, the last backup six of six succeeded, the next at 02:00, one destination holding six backups" width="860">
  </picture>
  <br>
  <sub>Shown in your GitHub theme, with made-up data.</sub>
</p>

The same screens the plugins draw, over SSH: overview, destinations,
schedules, accounts, logs, restore and settings.

| Key | Does |
|---|---|
| `1`–`7`, `tab` | switch screens |
| `j` / `k` | move |
| `l` | logs |
| `r` | read the screen again |
| `b` | back up the account under the cursor (on Accounts) |
| `a` / `e` / `R` / `d` | add, edit, run or remove a schedule (on Schedules) |
| `t` / `K` | test a destination, read its recovery key (on Destinations) |
| `u` / `i` | check for and install a release (on Settings) |
| `q` | quit |

Restore is read-only here for now, and so are settings apart from updates;
the browser interface does both. Every
page answers as data when asked with `Accept: application/json`, which is
what the terminal reads and what a script can:
[Scripting Gniza over its socket](docs/guide/scripting.md).

## What each panel gets

<details>
<summary><b>cPanel/WHM</b>: the reference</summary>

Split-payload backups through `pkgacct`, account hooks, restore through
`restorepkg`, and single-item restore of files, databases, mail, cron,
domains, DNS and SSL. Account holders get a tile of their own. Termination
and suspension are handled safely
([ADR 14](docs/adr/0014-account-termination-safety.md),
[ADR 15](docs/adr/0015-suspension-preservation.md)).
See [the cPanel guide](docs/guide/cpanel.md).

</details>

<details>
<summary><b>DirectAdmin</b>: since v0.3.0</summary>

Accounts are listed, hooked, backed up and restored through DirectAdmin's own
tools. A backup asks DirectAdmin for the account's records without its files,
and hands restic the home directory as a path, so nightly runs store only
what changed ([ADR 21](docs/adr/0021-the-account-is-read-where-it-lies.md)).
An account the server no longer has is restored, not refused.

Account holders have their own **Gniza Backups** page. There they save a copy
of their home directory, a mailbox or the whole account from any restore
point into `gniza-downloads` in their home directory.

Not built yet: putting part of an account back into the live account from
that page, schedule exclusions beyond the home directory, and putting the
server's own configuration back (it is backed up as `@system`).
[The DirectAdmin guide](docs/guide/directadmin.md) has the full list.

</details>

<details>
<summary><b>A server with no panel</b>: since v0.3.6</summary>

Nothing says what an account is there, so the operator does: a folder with
its MySQL and PostgreSQL databases ticked beside it, or a docker or podman
container, each backed up as a source of its own. Folders under `/var/www`,
`/srv` and `/opt` are offered, not assumed
([ADR 22](docs/adr/0022-a-server-without-a-panel.md),
[ADR 25](docs/adr/0025-what-to-back-up-on-a-server-without-a-panel.md)).
The system backup takes the web, PHP, database, container, cron and SSH
configuration, the certificates, the unit files and a manifest of packages,
containers and volumes.

The browser pages are reachable on `127.0.0.1:8443` over `ssh -L`, on every
address over TLS, or not at all, as the installer asks. Either way the door
is a password with a lockout behind it
([ADR 24](docs/adr/0024-a-browser-on-a-server-without-a-panel.md)).
Restore of files and databases is written but not yet proved on a live
server. See [the plain-server guide](docs/guide/plain-server.md).

</details>

## Keeping it current

**Settings → This copy of Gniza** installs a newer release: one button, a
confirmation, and a card that says how it went. The check reads a version
number from GitHub once a day and installs nothing on its own; Settings turns
it off. **Settings → Where updates come from** can follow the `dist` branch
instead: whatever was last built rather than last released, checked with the
same key.

## Removing it

**Settings → Remove Gniza from this server**, or in a root shell:

```bash
sh /usr/local/share/gniza/uninstall.sh
```

It removes the service, the plugin, its hooks, the programs and restic's
cache. **It never touches your backups.** It also leaves
`/etc/gniza/master.key` and `/var/lib/gniza/state.db`, so a reinstall picks up
the same destinations, schedules and history. `--everything` removes those
too, after asking; `--yes` answers where there is no terminal.

## How it works

Gniza runs in one of two shapes. Both run the same code for the parts that
make a backup correct.

- **Standalone:** one server backing itself up, managed from its panel's
  plugin or the terminal. No controller, no database server, no second
  machine. This is the way in.
- **Fleet:** many servers, a controller that schedules them, and a separate
  maintenance host that holds the only credentials able to delete backups.
  More machinery, and the only shape in which an attacker with root on a
  server cannot destroy your backup history
  ([ADR 7](docs/adr/0007-standalone-mode.md)).

```
Controller ──control only──> Agent (per server) ──data──> Destinations
                                                               ▲
                             Maintenance runner ─────delete────┘
```

Backup data flows straight from each server to its destinations. The
controller schedules work and records state; it never carries backup bytes.

| Binary | Runs on | Does |
|---|---|---|
| `gniza-agent -standalone` | one server | everything on its own: local state, its own schedule, the interface behind the plugin and the terminal |
| `gniza.cgi` / the DirectAdmin plugin | that server | passes the panel's administrator through to the interface |
| `gniza-controller` | trusted infrastructure | agent API over mTLS, scheduler, credential vault, administration CLI |
| `gniza-agent` | every server | polls for jobs, stages a payload once, uploads it to each target repository |
| `gniza-maintenance` | trusted infrastructure | provisions repositories, applies retention, verifies integrity, rehearses restores |

<details>
<summary><b>Five decisions worth knowing before reading the code</b></summary>

1. **Never feed restic a compressed archive.** A gzip stream defeats
   content-defined chunking. Every provider reads the account's files where
   they lie, and the e2e suite asserts that a second unchanged backup stores
   under a tenth of what it reads (DESIGN §4).
2. **Chunker parameters are chosen once, forever.** Every repository after a
   server's first is created with `--copy-chunker-params`, so replicating with
   `restic copy` stays possible (DESIGN §7).
3. **Restore is a job like any other.** It runs on the server, reads only the
   repository named, and applies to the live account only when asked
   (DESIGN §10).
4. **Secrets never reach argv.** `/proc/<pid>/cmdline` is world-readable on a
   shared server. Credentials go in the child environment and passwords in
   short-lived mode-0600 files (DESIGN §5, §11).
5. **The panel is behind an interface.** A provider says what it can do and a
   layout says where it keeps things; nothing downstream has a cPanel default
   to fall back to ([ADR 19](docs/adr/0019-the-panel-behind-an-interface.md)).

</details>

In fleet mode the maintenance runner is not optional: destinations run
`rest-server --append-only`, which rejects deletes, so nothing on a server can
prune. The whole design, with the reasoning behind each part, is in
[docs/DESIGN.md](docs/DESIGN.md).

## Status

| Area | State |
|---|---|
| cPanel/WHM: provider, plugin, customer tile, hooks, termination and suspension safety | working, in production |
| DirectAdmin: provider, plugin, hooks, lean backup, restore of existing and deleted accounts, customer page | working, in production; granular restore, and putting parts back from the customer page, not built |
| Plain server: provider, package, system backup, browser interface behind a password | working; restore not yet proved live |
| Terminal interface | destinations, schedules, backups, logs, release updates; restore and other settings read-only |
| Standalone: scheduling, retention, rehearsals, update from release or dist branch | working; rehearsals fail on plain servers for now |
| Fleet: controller API, mTLS, job leasing, scheduler, vault, maintenance runner | working, covered by the e2e suite |
| Controller web UI | not built; the API and CLI are the fleet interface |
| Azure, GCS and rclone destinations | not built |

## Documentation

| Page | What it covers |
|---|---|
| [Getting started](docs/guide/getting-started.md) | Install, add a destination, take the first backup |
| [Destinations](docs/guide/destinations.md) | SFTP, S3, restic REST, local disk, and the recovery key |
| [Schedules](docs/guide/schedules.md) | When backups run, what they contain, how long they are kept |
| [Accounts](docs/guide/accounts.md) | Coverage per account, backing one up now, termination and suspension safety |
| [Restoring](docs/guide/restoring.md) | Whole accounts, deleted accounts, single files and items, disaster recovery |
| [Logs](docs/guide/logs.md) and [Settings](docs/guide/settings.md) | What each log holds; concurrency, staging, rehearsals, alerts |
| [For account holders](docs/guide/for-account-holders.md) | What your customers see |
| [Scripting](docs/guide/scripting.md) | The admin socket as data |
| [Troubleshooting](docs/guide/troubleshooting.md) | Where to look when something fails, and how to report it |
| [cPanel](docs/guide/cpanel.md), [DirectAdmin](docs/guide/directadmin.md), [plain server](docs/guide/plain-server.md) | What each panel does differently |
| [DESIGN.md](docs/DESIGN.md) and [ADRs](docs/adr/) | The design, and one file per decision with what it costs |

## Translations

[![Translation status](https://translate.jabali-panel.com/widget/gniza/svg-badge.svg)](https://translate.jabali-panel.com/engage/gniza/)

Gniza is translated on Weblate at
**<https://translate.jabali-panel.com/projects/gniza/>**. English is the
source; every other language is written there and committed back here. The
account holder's page inside cPanel and DirectAdmin speaks the language the
account's own panel is set to; the operator's pages, the service's messages
and the terminal follow.

<details>
<summary>For translators</summary>

Sign up at [translate.jabali-panel.com](https://translate.jabali-panel.com/engage/gniza/)
and translate in the browser: no git, no build. Read the project's
instructions there first; the short version:

- Translations are plain text. HTML you type is shown as it is, not
  interpreted.
- Keep every `{{placeholder}}` exactly as written, with no spaces inside the
  braces. You may move one to suit your word order, never rename or drop it.
- Do not translate product names: Gniza, cPanel, DirectAdmin, restic, MySQL,
  MariaDB, AutoSSL.
- If an English string is unclear or wrong, comment on it rather than
  guessing; it is fixed at the source, once, for every language.

Missing your language? Add it on Weblate, or open an issue.

</details>

<details>
<summary>For developers</summary>

- **`internal/i18n/locales/en/*.json` is the only catalog edited by hand.**
  Weblate owns the other languages; a hand edit there is overwritten.
- One file per area (`common`, `user`, and later `admin`, `messages`, `tui`).
  Keys are i18next JSON v4: nested objects, plurals as `_one` and `_other`,
  values as `{{name}}`.
- Templates say `{{t "user.home.choose"}}`, or `{{th "key" "name" (strong
  .Value)}}` when a value is markup the page builds; Go says
  `i18n.T(lang, "key", "name", value)`. Add the key and its English in the
  commit that uses it: `TestEveryKeyThePagesNameHasWords` fails otherwise.
- A key that only looks like a plural (`select_one`) is refused by
  `TestOnlyPluralsEndInAPluralSuffix`: Weblate would split it into forms.

</details>

## Contributing

**Found a bug?** Use the bug icon at the foot of the interface's sidebar. It
gathers versions, recent failures and the service's last log lines, removes
passwords, keys and tokens, and opens a
[GitHub issue](https://github.com/shukiv/gniza/issues) for you to read before
you send it.

**Found a security problem?** Please report it privately through
[GitHub's vulnerability reporting](https://github.com/shukiv/gniza/security/advisories/new),
not in a public issue.

**Building and testing:**

```bash
make            # fmt, vet, test, build
make test       # unit tests; suites needing external services skip themselves
make plugin     # the three release tarballs: cPanel, DirectAdmin, plain
make css        # recompile the plugin stylesheet (Tailwind + daisyUI); the result is committed
make tools      # install the pinned restic and rest-server used by make e2e
make e2e        # the whole pipeline against real PostgreSQL, restic and rest-server
```

Go 1.26. Direct dependencies: `pgx/v5`, `robfig/cron/v3`, `x/crypto`,
`klauspost/compress`, and bubbletea with lipgloss and bubbles for the
terminal. `make e2e` writes to `.tmp/`, not `/tmp`, and sits behind the `e2e`
build tag. `gniza-agent -fake-cpanel-root <dir>` swaps in a synthetic cPanel
provider, which is how the agent runs on a machine with no panel.

To try a build on a server, copy its tarball over, unpack it and run
`sh <dir>/install.sh` as root, through `sh` because cPanel mounts `/tmp`
noexec. A tag beginning `v` builds the same three tarballs, their checksums
and `get.sh` as a GitHub release ([the workflow](.github/workflows/release.yml));
the binaries are static and built with `-trimpath`.

<details>
<summary>Where things are</summary>

```
cmd/
  agent/          runs on each server: standalone, fleet agent, terminal interface
  controller/     agent API, scheduler and administration CLI
  maintenance/    provisioning, retention, integrity checks
internal/
  panel/          the Provider and Layout interfaces every panel implements
  cpanel/         cPanel provider: pkgacct, restorepkg, and a synthetic one
  directadmin/    DirectAdmin provider
  plain/          a server with no panel
  layout/         where each panel keeps things inside an archive
  agent/          the job loop and the controller client
  node/           standalone engine: scheduling and running work with no controller
  nodestore/      standalone state in bbolt
  webui/          the pages the plugins proxy to
  answer/         a page as JSON, for the terminal and for scripts
  tui/            the terminal interface
  granular/       single-item restore
  reassemble/     rebuilding an archive from split backup parts
  update/         installing a release or a dist-branch build in place
  notify/         SMTP, ntfy, Telegram, webhook
  destination/    storage endpoints: URI, environment, ssh options, preflight
  repobuild/      from sealed credentials to a usable repository
  resticrun/      the single restic execution path
  staging/        scratch space allocation and reclamation
  controller/     fleet service layer, agent API, scheduler
  maintenance/    repository upkeep with delete-capable credentials
  store/          PostgreSQL queries and the migration runner
  vault/          envelope encryption for stored credentials
  e2e/            the whole pipeline against real dependencies
migrations/       PostgreSQL schema (fleet mode)
packaging/
  whm/            WHM plugin, get.sh, installers
  cpanel/         the customer-facing cPanel tile
  directadmin/    DirectAdmin plugin
  plain/          the plain package
docs/             guide, DESIGN.md, release notes, architecture decision records
```

</details>

## License

AGPL-3.0 — see [LICENSE](LICENSE).

<p align="right"><a href="#top">Back to top ↑</a></p>
