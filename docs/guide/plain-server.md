# A server without a panel

Gniza runs on a server that has no cPanel and no DirectAdmin: a LAMP box,
a docker or podman host. The same one-liner installs it; `get.sh` finds
neither panel directory and takes the plain package (ADR 0022).

```bash
curl -fsSL https://github.com/shukiv/gniza/releases/latest/download/get.sh | sh
```

## Choosing what to back up

Nothing on a server without a panel says what an account is, so you do.
The choosing is in the schedule form, where a panel server's form asks
which accounts: one tab per kind, and each row ticked becomes a
*source*, backed up on its own, under its name, the way a panel's
account would be. The **Sources** page (screen 4 in the terminal) lists
what was chosen, with its state and last backup, and is where a source
is removed; in the terminal it is also where the choosing is, with a
form per kind.

- **Folders.** The server's directories as a tree from `/`, with
  `/var/www`, `/srv` and `/opt` a click away and a path bar that opens
  the tree down to any folder typed: open a folder to look inside it
  (its files are shown, greyed, so it can be recognised), tick it to back
  it up. What is ticked gathers in the table above the tree. A folder
  already backed up, or inside one that is, says so and cannot be ticked
  again. Each is backed up from where it lies, files and all, and is
  named after itself; a folder can also be named by hand, with a name of
  one's choosing, under the tree. In the terminal the folders under
  those three roots are offered as toggles instead.
- **MySQL** and **PostgreSQL.** Every database the `mysql` or `psql`
  client can see, in a table with its size and who has rights on it --
  each MySQL user with its privileges, PostgreSQL's owner -- all
  ticked by default, with a box in the header to tick or untick the
  column. Each becomes a source called `mysql-<name>` or `pg-<name>`,
  dumped on every run. Beside the databases on each tab, **Users**
  lists every database user or role the server has, what authenticates
  it and what it can reach -- a MySQL user's privileges on every
  database or on single ones, a PostgreSQL role's attributes, the
  databases it owns and its rights on others -- all ticked by default
  too, with a box in that header. A user ticked is kept with each
  source that dumps a database it has rights on (ticking it ticks those
  databases): its password hash or verifier and its rights on those
  databases go beside the dumps, and a restore makes the user again
  with the password it had. For PostgreSQL that happens before the dump
  is loaded, since a dump names the role that owns its tables and would
  stop at the first of them on a server without it. The server's own
  users -- root, mysql, mariadb.sys, postgres -- are shown and not
  offered. Every user's grants (`SHOW GRANTS`) and every role
  (`pg_dumpall --roles-only`) are also kept beside the record, for
  reference.
- **Docker / Podman.** Every container, grouped under the stack its
  compose file makes, with its image, status and how many mounts it
  has; a box on the stack ticks the whole stack. Each ticked container
  becomes one source per volume and bind mount, read where it lies on
  this machine, with the container's description and compose file kept
  beside every backup. The stack's configuration -- the folder its
  compose file and `.env` live in -- and the engine's (`/etc/docker`,
  `/etc/containers`) are offered as folders under it. A database that
  lives inside a running container is not consistent when its volume
  is read: back it up from its own tab instead, or stop the container
  for the backup.

Nothing is backed up until it is chosen; the page opens on the form
until something is. A source can be removed at any time, on the What to
back up page; the backups already taken of it stay at the destinations,
and choosing it again under the same name carries its history on.

In the schedule form the same tables sit where a panel's form asks
which accounts, and what is ticked is what the schedule covers. A row
already on the list is ticked by its name there; a fresh row ticked
goes on the list when the schedule is saved. Every source on the list
ticked means *everything, now and later*: a source chosen afterwards
is covered too, and that is the schedule *Back up all* runs. Leave one
out and the schedule covers only what is ticked. A source that stands
behind several rows -- a folder chosen together with its databases, in
the form's first shape -- ticks and unticks as one. So the first
schedule can be the whole setup: tick the databases, the folders and
the stacks, save, and they are chosen and covered in one go.

The database lists come from the `mysql` and `psql` clients on the
server; a client that is not there, or cannot connect, is said on its
tab. `psql`, `pg_dump` and `pg_dumpall` run as the `postgres` unix
account. The container list comes from `docker ps -a` and `podman ps
-a`, and one `inspect` of them all for the stacks and the mounts. In
the terminal the keys are `a` folders, `m` MySQL, `p` PostgreSQL, `c`
containers, `d` remove.

To change which folders are offered, edit `/etc/gniza/plain.env` and
restart the service:

```
GNIZA_PLAIN_ROOTS=/var/www,/home/deploy/sites
```

```bash
systemctl restart gniza
```

The files are read where they lie; only the dumps and a record of what
the source is are written to staging. The system backup, when a schedule
includes it, takes the web, PHP, database, container, cron and SSH
configuration, the certificates and the unit files, with a list of the
installed packages and of the containers and volumes present.

## Setting it up from the terminal

There is no page to open on a server with no panel. The service listens
on a unix socket, and the terminal interface reads the same pages the
plugins draw from it:

```bash
gniza-agent -tui
```

Run it as root; the socket is root's. The screens are the plugins'
screens, numbered along the top: 1 Overview, 2 Destinations, 3
Schedules, 4 Accounts, 5 Logs, 6 Restore, 7 Settings. The foot of every
screen says what the keys do there. The first hour is:

1. On Destinations, press `a`. A local disk or mounted share needs a
   name and a directory; another Linux server needs its address, a
   user there and that user's password once, which installs Gniza's
   key and is then discarded. The server's host key is shown before
   anything is sent to it.
2. The recovery key is shown when the destination is ready. Write it
   down somewhere that survives this server, then press `n`. The
   destinations screen warns until that is done, because the disaster
   the backups exist for is also the one that destroys the only copy.
3. On Schedules, press `a`. The defaults are nightly at two, split
   shape, the server's own configuration included, seven daily, four
   weekly and six monthly backups kept, written to every destination,
   over everything on the Sources list. A schedule is refused
   until the destination's recovery key has been taken off the server
   (`K` on Destinations reads it, `n` says it is stored elsewhere); the
   screen says so above the form.
4. On Sources, `a` chooses folders, `m` MySQL databases, `p`
   PostgreSQL databases and `c` containers with their stacks; the
   databases and containers come up ticked. `b` backs up the source
   under the cursor now, and `B` runs the schedule over every source.
   Logs shows what happened. (In a browser the schedule form carries
   the same tables, so steps 3 and 4 are one form there.)

The same forms are posted with `curl` from a script. Every request
carries the CSRF token from any page. [Scripting](scripting.md) says
what each form answers as data, how to follow a restore, and why a
scripted add leaves the recovery key out of its answer:

```bash
S=/var/run/gniza/admin/ui.sock
CSRF=$(curl -s --unix-socket $S http://x/settings | grep -o 'name="csrf" value="[^"]*"' | head -1 | sed 's/.*value="//; s/"//')
curl -s --unix-socket $S -X POST http://x/destinations/add \
  -d "csrf=$CSRF" -d "name=usb" -d "type=local" -d "root=/mnt/backups/gniza"
curl -s --unix-socket $S -X POST http://x/schedule/save \
  -d "csrf=$CSRF" -d "name=Nightly" -d "cron=0 2 * * *" -d "mode=split" \
  -d "enabled=1" -d "include_system=1" -d "scope=all" \
  -d "keep_daily=7" -d "keep_weekly=4" -d "keep_monthly=6" \
  -d "mysql=shop" -d "folder=/var/www/shop"
curl -s --unix-socket $S -X POST http://x/accounts/add \
  -d "csrf=$CSRF" -d "tab=folders" -d "folder=/var/www/shop" -d "folder_path=/opt/stack"
curl -s --unix-socket $S -X POST http://x/accounts/add \
  -d "csrf=$CSRF" -d "tab=mysql" -d "mysql=shop" -d "mysql=shop_wp"
curl -s --unix-socket $S -X POST http://x/accounts/add \
  -d "csrf=$CSRF" -d "tab=containers" -d "container=docker/web" -d "folder=/srv/web"
curl -s --unix-socket $S -X POST http://x/accounts/backup -d "csrf=$CSRF" -d "account=mysql-shop"
```

The schedule form takes the same `folder`, `mysql`, `postgresql` and
`container` fields as `/accounts/add`, adds them, and covers them;
`source=<name>` ticks one already on the list; `mysql_user=<user@host>`
keeps an account with the sources that dump its databases. With every source ticked,
or with `scope=all` and nothing ticked, the schedule covers everything
now and later; otherwise only what was ticked. A schedule over nothing
is refused. `http://x/accounts/browse?dir=/var` lists what is under
one directory, folders then files, as the folders tab's tree reads it:
each entry's kind, size and whether it is a link, which source backs it
up already (`ChosenAs`), and which source the directory itself is inside
(`Within`).

Any page reads as data with `-H 'Accept: application/json'`: `http://x/`,
`http://x/accounts` (`http://x/accounts?add=1` carries what there is to
choose from), `http://x/destinations`, `http://x/schedule`,
`http://x/logs?tab=backups`, `http://x/settings`.

## From a browser

The same pages the panels show, on a TCP address, behind a password
([ADR 0024](../adr/0024-a-browser-on-a-server-without-a-panel.md)). The
installer asks where it should listen:

| Choice | Address | How to reach it |
|---|---|---|
| this machine only (the default) | `127.0.0.1:8443` | from your own machine, `ssh -L 8443:127.0.0.1:8443 root@<server>`, then open `http://127.0.0.1:8443/` |
| every address | `0.0.0.0:8443` | `https://<server>:8443/` from anywhere; open port 8443 in the firewall |
| nowhere | | the terminal interface only |

The first choice is the safe one: the port never leaves the machine and
ssh is the door. The second puts a root service on the internet with its
password as the only door, so choose it knowingly, and with a password
you would not use anywhere else.

The installer asks for the password on the terminal, without echo, and
keeps its hash in `/etc/gniza/web/password`. To change it later:

```bash
gniza-agent -web-set-password
```

It applies to the next sign-in; nothing restarts. A script sets it with
`GNIZA_WEB_PASSWORD=... gniza-agent -web-set-password`, or pipes it on
stdin. Five wrong passwords from one address start a wait of thirty
seconds that doubles with each wrong one after it.

On every address the interface is TLS. A self-signed certificate is made
on the service's first start, at `/etc/gniza/web/cert.pem` with its key
beside it, and the browser will say so the first time. Compare the
fingerprint the browser shows with the server's before accepting it:

```bash
openssl x509 -in /etc/gniza/web/cert.pem -noout -fingerprint -sha256
```

The service log says the same fingerprint when it starts. To use a
certificate of your own, put the pair at those two paths and restart the
service.

To change the address, or turn the interface off, edit
`GNIZA_WEB_LISTEN` in `/etc/gniza/plain.env` and restart the service. An
unattended install answers with the same variable set before the
installer runs (`GNIZA_WEB_LISTEN=` empty means none) and
`GNIZA_WEB_PASSWORD` for the password. With no terminal and no password
given, the address is set to `127.0.0.1:8443` and no password is: the
service does not open the door until one has been set with
`gniza-agent -web-set-password`, and says so in its log. That is also
what happens on a plain server that upgrades itself to this release.

A sign-out is in the rail's foot. A session ends twelve hours after it
began, an hour after it was last used, or when the service restarts,
which it does to upgrade itself.

## Restore

There is no native restore to hand an archive to. What a plain server
restores is files and databases: the files go back over the source's
folder (a file added since the backup stays), and a dump is loaded into
a database the source was chosen with, created first if it is gone; a
PostgreSQL dump is the one whose name ends in `.pg`. A whole-account restore is refused as
unverified, on purpose. The terminal's Restore screen shows what has
been restored; asking for one from the terminal is not written yet
(bead `cprest-91g.2`), so a restore is asked for from the browser, or
the form is posted with `curl`. None of this has been proved on a live plain server yet;
the drill is bead `cprest-44s`.

## Remove

```bash
sh /usr/local/share/gniza/uninstall.sh
```

What was installed is moved under `/var/lib/gniza/removed/`, and the
backups, the state database and `/etc/gniza` stay, so a reinstall comes
back with the same destinations, schedules and history.

```bash
sh /usr/local/share/gniza/uninstall.sh --everything
```

deletes those too: `/etc/gniza` with the master key, the browser
password and the SSH keys, `/var/lib/gniza` with the state database and
what was moved aside, `/var/cache/gniza`, `/usr/local/bin/restic` and
`/usr/local/share/gniza`. Nothing of Gniza is left on the server. It
asks for the phrase `delete everything` on the terminal first, because
without the master key the recovery key you wrote down is the only way
into the backups; `--yes` answers for a script. The backups at the
destinations are never touched, and the public key an SFTP destination
was given stays in its `authorized_keys` until removed there.
