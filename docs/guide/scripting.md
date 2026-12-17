# Scripting Gniza over its socket

Everything the browser interface does, a script on the server can do over
the admin socket, `/var/run/gniza/admin/ui.sock`. The socket is root's
only. Every page answers as data when it is asked with
`Accept: application/json`, and every form a browser posts, a script can
post. The terminal interface (`gniza-agent -tui`) works the same way.

```bash
S=/var/run/gniza/admin/ui.sock
get()  { curl -sS --unix-socket "$S" -H 'Accept: application/json' "http://x/?p=$1"; }
post() { local route=$1; shift
         curl -sS --unix-socket "$S" -H 'Accept: application/json' \
              --data-urlencode "csrf=$CSRF" "$@" "http://x/?p=$route"; }
```

## Pages as data

`get restore` answers one JSON object on one line:

| Field | What it is |
|---|---|
| `title`, `nav` | The page's name |
| `csrf` | The token every form needs |
| `flash` | `{kind, message}` when the page was reached by a redirect |
| `data` | The page's own view, the fields its template draws |
| `running` | What is backing up or restoring now |
| `version`, `panel` | The build answering, and the panel it runs on |

Read it with `jq`, not `grep`. The answer is a single line, so
`grep -v csrf` throws all of it away.

The route can go in `p` or in the path: `http://x/?p=logs&tab=restores`
and `http://x/logs?tab=restores` are the same page.

## The token

```bash
CSRF=$(get accounts | jq -r .csrf)
```

Every POST carries it. It changes when the service restarts. A form sent
with an old one is answered `403`: read it again and send the form again.

## What a form answers

A form that finishes on a redirect answers `303 See Other`. Its
`Location` is the page a browser goes to next. Asked for data, the same
response also carries the outcome in its body:

```json
{"kind":"ok","message":"Queued. …","location":"?p=restore&…","restore":"9cfcdd5c…"}
```

`kind` is `ok`, `warn` or `error`. `restore` is there when the form queued
a restore. Run curl without `-L` to read this body. With `-L`, curl follows
the redirect and prints the next page as data, with the same message in its
`flash`.

A form that draws a page instead of redirecting answers that page as
data. A refused form says why in `data.FormError`. An SFTP destination
asks you to agree to the server's host key first: `data.ConfirmHost`,
`data.HostKeyType` and `data.HostFingerprint`. Check the fingerprint, then
send the same form again with `confirm_fingerprint=<fingerprint>`.

Some forms replace live data, such as a restore with `apply=1`. Those
answer with a question first. Send the same form with `confirm=1` to go
ahead.

## Restoring

1. **Which destination.** `get restore | jq '.data.Repositories[] | {name, repository: .Repository.id}'`
2. **Which backup.** `get "restore&account=$A&repository=$R"` lists
   `data.Snapshots[]`, newest first: `{id, short_id, time, paths}`.
3. **What it holds of one kind.**
   `get "restore&account=$A&repository=$R&snapshot=$SNAP&item=database"`
   lists `data.Items[].Name`. The kinds are `files`, `website`,
   `mailbox`, `database`, `dbusers`, `dns`, `domains`, `ssl`, `cron`,
   `ftp` and `settings`.
4. **Ask for it.**
   - One part of an account, left on the server to collect:
     `post restore/items -d account=$A -d repository=$R -d snapshot=$SNAP -d item=database -d name=$DB`.
     Repeat `name` for more than one. To write it back into the live
     account instead, add `-d apply=1 -d confirm=1`.
   - Files, put in a directory of your choosing. Nothing is overwritten:
     `post restore/start -d account=$A -d repository=$R -d snapshot=$SNAP --data-urlencode "paths=$P" -d target=/root/recovered`.
     Put one path per line in `paths`.
   - A whole account, rebuilt as an archive and left on the server:
     `post restore/start -d account=$A -d repository=$R -d snapshot=$SNAP`.
     `-d apply=1 -d confirm=1` overwrites the live account with it.
5. **Follow it.** Read the id from the answer, then search the restore log
   for it:

```bash
# No id means nothing was queued: the answer was a refusal or a question.
ID=$(post restore/items -d account=$A -d repository=$R -d snapshot=$SNAP \
       -d item=database -d name=$DB | jq -er .restore) || exit 1
for i in $(seq 360); do            # an hour at most
  get "logs&tab=restores&q=$ID" | jq -e '.data.Restores[0].status | test("pending|running") | not' >/dev/null && break
  sleep 10
done
get "logs&tab=restores&q=$ID" | jq '.data.Restores[0] | {status, error, archive_path, restored_to}'
```

`status` ends as `success`, `partial_success`, `failed` or `cancelled`.
`archive_path` is the file a restore left to collect, under the staging
directory. `restored_to` is where files were put. The browser's Restore
page shows the same restore under "The restore you just asked for", with
a download button.

## The recovery key

A new destination makes a repository whose password exists only on this
server. In the browser, adding a destination ends on that key. As data,
`destinations/add` leaves the key out of its answer: an answer gets
printed into terminals, logs and transcripts, and the key would go with
it. `data.RevealedID` names the new repository. Save the key straight to
a file and move it off the server:

```bash
umask 077
post destinations/recovery/card -d repository="$RID" -o /root/gniza-recovery-key.txt
```

That download also records the key as taken. Without that record, Gniza
refuses to remove the destination. Send `reveal=1` only from something
that shows the key to a person and keeps it nowhere, as the terminal
interface does.

## Installing a release

```bash
pgrep -x restic && exit 1          # not while a backup or restore runs
post settings/update/check
post settings/update/install -d version=v0.3.26 -d confirm=1
sleep 30; get settings | jq -r .version
```

Right after a release is published, the check may not offer it yet. Try
again a minute later.
