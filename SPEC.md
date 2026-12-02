# plane-sync — specification (v0.2.0)

## Purpose

`plane-sync` lets a coding agent, or a person, work with the work items of one Plane project as
markdown files on disk, instead of through MCP or API calls. It copies work items between Plane
and a local directory. All change detection and conflict refusal is deterministic, so the agent
never has to reason about it.

Guarantees:

- It never deletes a work item or a comment on Plane.
- It never merges. When an item has changed on both sides it refuses to transfer that item,
  reports the conflict loudly, and puts both versions on disk for a person or agent to merge.
- It never overwrites one side's change with the other's unless told to with `-f`.

## Commands

```
plane-sync init --workspace SLUG --project IDENTIFIER [--layout status|priority|due-date] [--api-base URL]
plane-sync pull [ITEM...] [-f] [-n]
plane-sync push [ITEM...] [-f] [-n]
plane-sync sync [ITEM...] [-n]
plane-sync status [ITEM...] [--diff]
plane-sync fix-relationships [-n]
plane-sync resolve ITEM... [-n]
plane-sync info
plane-sync --version | --skill | --help
```

Every command accepts `--dir PATH`, the sync directory to work on (see "Choosing the sync
directory").

- `ITEM` is an item identifier such as `EXAMPLE-21`, in any letter case. With no `ITEM`:
  `pull` and `sync` cover every item in the project, on Plane or in the local files; `push` and
  `status` cover every item with a local file or record. A named item that exists neither
  locally nor on Plane is an error.
- `pull` copies changes from Plane to the files. `push` copies changes from the files to Plane.
  `sync` does both, per item: it pulls an item that changed only on Plane, pushes one that
  changed only locally, and reports a conflict for one that changed on both. `sync` never forces.
- `-f` / `--force` (`pull`, `push`) completes an operation that would otherwise be refused,
  overwriting the other side (see "pull" and "push"). It does not override the lock.
- `-n` / `--dry-run` does all the work (reads the files and records, makes the same API reads,
  runs the same checks and refusals) but writes nothing, and reports each write it would have
  made (see "Dry run").
- `init` sets up a sync directory for one Plane project. It creates `.plane/` with a filled-in
  `config.yml` and empty bookkeeping, in the sync directory if one is chosen by `--dir` or
  `PLANE_SYNC_DIR` (creating that directory if missing), otherwise in the current directory.
  Before writing anything it checks that `PLANE_SO_API_KEY` is set, that the workspace exists,
  and that the project exists (its identifier is matched ignoring case); it refuses if `.plane/`
  already exists in that directory or any parent of it. It does not pull. It prints the lines a
  git-tracked sync directory should have in its `.gitignore` (`.plane/` and `*.remote`, and
  `.env` if the API key is kept there) but does not edit `.gitignore`. `--layout` chooses the
  layout (default `status`); `--api-base` the API base URL (default Plane Cloud,
  `https://api.plane.so/api/v1`).
- `status` changes nothing and makes **no API calls**. It lists, one line per item, each item
  file that is changed, new or deleted since the last sync, and each item in conflict (with a
  `.remote` file); a file that cannot be read is reported as an error. With nothing to list it
  says `no local changes`. With `--diff`, or when `ITEM`s are named, it also shows a unified
  diff from the base copy (see "Base copy") to the current file; named items that are unchanged
  are listed as `unchanged`.
- `resolve` marks conflicts as merged by hand (see "Resolving a conflict"). No API calls.
- `fix-relationships` makes relations agree across local files (see "Relationship
  consistency"). No API calls. It also runs automatically as the first step of `push` and `sync`.
- `info` shows what "Choosing the sync directory" resolved to, as `name: value` lines:
  `sync dir` (where the item files are), `sync dir from` (where that setting came from),
  `api key from` (the source, never the key itself, or `not set`), and one `env file:` line for
  each `.env` that supplied a setting in use, naming those settings (`env file: none` if no
  `.env` did). Paths are absolute with symlinks resolved. It makes no API calls and takes no
  lock. If the chosen directory has no `.plane/`, it prints all this and then fails.
- `--version` prints the version, such as `v0.2.0`.
- `--skill` prints a skill file for AI agents: markdown with `name` and `description` front
  matter, covering how to find and edit item files, the file format, creating items, resolving
  conflicts, and what to ask the user first. It needs no command, sync directory or API key, so
  its output can be saved directly as a skill file.
- `--help` lists the commands and options.

### Output and exit status

- What a run did (files written, created, moved or deleted; writes sent to Plane; notices) is
  reported on standard output, one line per action. Refusals, warnings, progress and the
  "using directory" notice go to standard error.
- Refusals and errors are repeated in a summary at the end of the run (`N refused or failed`).
  They are printed in red when standard error is a terminal and `NO_COLOR` is not set.
- The exit status is `0` when everything requested was done, and `1` when any item was refused
  or failed, so scripts and agents cannot miss a refusal. An interrupted run (Ctrl-C or
  termination) stops cleanly, releases the lock and exits `130`.
- A failure for one item is reported and the run continues with the other items, except when
  Plane rejects the API key (HTTP 401 or 403), which stops the run.

## The sync directory

```
<root>/
  .plane/
    config.yml      # workspace, project, API base URL, layout
    meta.db         # bookkeeping for change detection; never edited by hand
    lock            # present only while a run is active
  backlog/
    EXAMPLE-12.md
  todo/
  in-progress/
    EXAMPLE-21.md
  in-review/
  done/
  cancelled/
```

`<root>` is the directory containing `.plane/`. One sync directory serves one Plane project.

### Which files are items

- A `.md` file under `<root>` is an item file only if it starts with a YAML front matter block
  that has a `title:` field. Every other file (`README.md`, notes, anything else) is ignored,
  as are files and directories whose names start with `.`, and symbolic links.
- An existing item is found by its `id:`; its file is named `<IDENTIFIER>.md`. Two item files
  with the same `id:` are an error.
- An item file with no `id:`, or an `id:` that has no record from a previous sync, is a **new
  item** (see "push").
- `.env` files are never written by the tool and are never read as items.
- `<IDENTIFIER>.md.remote` files are the server's version of an item in conflict (see
  "Resolving a conflict"). They are never read as items.

### Organising the files

- **Directories carry no meaning.** The file's contents are the only source of truth. Where a
  file is plays no part in change detection or in what is sent. Moving a file by hand changes
  nothing about the item.
- **The tool organises the files.** At the end of every `pull`, `push` and `sync`, it moves
  each item file (and its `.remote` file) to the directory its *contents* say it belongs in,
  creating directories as needed and removing ones it emptied. A file someone moved by hand is
  put back, with a one-line notice saying where it went. A file is never moved onto an existing
  file: the move is skipped with a warning.
- **Layouts.** How files are organised is a layout, chosen with `layout:` in
  `.plane/config.yml`. A layout is only a function from file contents to a directory name.
  Changing the layout reorganises every file on the next run.

  | Layout | Directory from | Directory name |
  |---|---|---|
  | `status` (default) | `state:` | lower-case, spaces and slashes to `-`: `in-progress/`; `no-state/` when unset |
  | `priority` | `priority:` | `urgent/`, `high/`, `medium/`, `low/`, `none/` |
  | `due-date` | `target_date:` | `YYYY-MM-DD/`, e.g. `2026-12-05/`; `no-due-date/` when unset |

- Dates in files and directory names are always `YYYY-MM-DD`.

## Choosing the sync directory

The sync directory is normally separate from the code it belongs to: the agent works in
`~/code/my-app/` and the items live in `~/code/my-app-plane/`. One line in the code project's
`.env` is then enough, and the agent passes nothing:

```sh
# ~/code/my-app/.env
PLANE_SYNC_DIR=../my-app-plane
```

The first of these that is set wins:

1. `--dir PATH`.
2. `PLANE_SYNC_DIR` in the environment.
3. `PLANE_SYNC_DIR` in the nearest `.env` that sets it, looking in the current directory and
   then each parent, so it also works from a subdirectory of the code project.
4. Otherwise, the nearest directory at or above the current one that contains `.plane/`.

- A relative path from `--dir` or the environment starts at the current directory. A relative
  path from a `.env` starts at the directory holding that file, so it means the same place from
  any subdirectory. A leading `~/` is the home directory. Shell variables such as `$HOME` are
  not expanded.
- **No guessing:** with 1-3, `<root>` is exactly the directory named. If it has no `.plane/`,
  that is an error; parents are not searched. `--dir ""` is an error. An environment variable
  or `.env` entry that is empty counts as not set. A `.env` on the search path that cannot be
  read or parsed is an error, and the message does not quote the file.
- **Visibility:** with 1-3, every run says on standard error which directory it is using and
  where the setting came from, so a `PLANE_SYNC_DIR` left in the environment from another
  project, which overrides this project's `.env`, is noticed.
- **Paths in output** are full paths, so item files and `.remote` files can be opened from the
  code directory.

### API key

The key is `PLANE_SO_API_KEY`, taken from the first of: the environment; the nearest `.env` at
or above the current directory that sets it; `<root>/.env`. It is sent to Plane in the
`X-API-Key` header and is never written to any file or printed. A `.env` that holds it must be
git-ignored.

The tool takes only `PLANE_SYNC_DIR` and `PLANE_SO_API_KEY` from a `.env`; the rest of the file
is ignored, and the process environment is not changed.

## Item file format

Markdown with YAML front matter. Every field the tool syncs is in the file; nothing about an
item lives anywhere else.

```markdown
---
id: EXAMPLE-21
title: Fix interval prefix parsing
state: In Progress
priority: high              # urgent | high | medium | low | none
labels: [defect, cli]
modules: [Example module]
assignees: [jane]
parent: EXAMPLE-106         # omitted when there is none
blocked_by: [EXAMPLE-52]
blocking: []
start_date: 2026-11-20      # omitted when unset
target_date: null
---

# Description

Markdown body. Converted to/from Plane's HTML description.

# Comments

## 2026-11-29 09:15 · jane · c-7f3a9e
Existing comment text.

## new
A comment added locally. Pushed as a new comment; the heading is rewritten with its
date, author and id after the push.
```

Fields:

| Field | Meaning |
|---|---|
| `id` | The item's identifier. Omitted in a new item. |
| `title` | Required, not empty. |
| `state` | A state name. Required for an existing item; a new item without one gets the project's default state. |
| `priority` | `urgent`, `high`, `medium`, `low` or `none` (the default when unset). |
| `labels`, `modules`, `assignees` | Names (assignees by display name). Written sorted. |
| `parent` | The parent item's identifier; omitted when there is none. |
| `blocked_by`, `blocking` | Always written, as a list. |
| `relates_to`, `duplicate`, `start_after`, `start_before`, `finish_after`, `finish_before` | Written only when not empty. |
| `start_date` | `YYYY-MM-DD`; omitted when unset. |
| `target_date` | `YYYY-MM-DD` (Plane's due date); `null` when unset. |

Rules:

- Names, not UUIDs, appear everywhere (states, labels, modules, users, items). The tool maps
  names to UUIDs. An unknown or ambiguous name is an error for that item, and nothing is sent
  for it.
- A field the tool does not know is an error for that item, so a typo is never ignored silently.
- Relations may name items of other projects.
- The description is markdown, converted to and from Plane's HTML. Text in a description or
  comment that looks like a comment heading is escaped on pull so that it is never read as one.
- The `# Comments` section starts at the first `# Comments` heading that is followed by a
  comment heading or by nothing, so a description may contain that heading itself.
- A comment heading is `## YYYY-MM-DD HH:MM · AUTHOR · c-ID` (the time in UTC, the author's
  display name), or `## new` for a comment not yet pushed. The id is `c-` and the first six hex
  digits of the comment's UUID, or twelve if two comments on the item would otherwise share
  one. Comments are in the order they were created.
- Existing comments may be edited locally; the edit is pushed as a comment update. A comment's
  heading cannot be edited; push restores it. Removing a comment block from a file does **not**
  delete the comment: push sends nothing for it, prints a notice and puts the comment back in
  the file. A comment id the item did not have at the last sync, an id used twice, and an empty
  new comment are errors.
- Field and section order is fixed, so a pulled file is the same byte for byte when nothing
  changed.

## Change detection

For each item the tool keeps records (in `meta.db`) from the last time it synced that item.

### Local

The record holds a hash of the whole file as the tool last wrote it (after a pull) or read
it (after a push). It does not record the path.

- **Locally changed** = the file's current hash differs from the recorded hash. Moving a file is
  not a change.
- **New local item** = a file with no `id:`, or with an `id:` that has no record.
- **Locally deleted** = a record exists but there is no file.

### Base copy

The record also holds an exact copy of the item file as last synced: what pull wrote, or what
push sent (after any rewrite push does, such as filling in a new comment's heading). Its hash
is the recorded hash. It is used for:

- **Push:** the file is compared with the base copy, field by field and comment by comment, and
  only what differs is sent. An unchanged description is never re-sent, so it is never
  re-converted from markdown to HTML. Removed list entries (relations, labels, modules) are
  known, so they can be removed on Plane.
- `status --diff` and the "what changed" part of conflict reports.

### Remote

The record holds two timestamps, both in **server time**:

- `seen`: the work item's `last_activity_at` at the last sync. `updated_at` is not used: it
  misses comments, relation changes and some label changes (see "Plane API behaviour relied
  on").
- `wrote`: when the tool last wrote this item to Plane: the server time of the last write
  response in a push (the response's own `updated_at` or `created_at` where it has one,
  otherwise its HTTP `Date` header). Absent if the tool never wrote it.

Definitions:

- **Remotely changed** = the current `last_activity_at` is later than `seen`, **and** it is not
  the echo of our own write. A `last_activity_at` at or before `wrote` + 5 seconds is that
  echo; the tool then records it as the new `seen` without treating it as a remote change.
- **New remote item** = on Plane (not archived), with no record.
- **Remotely deleted** = a record exists but the item is no longer in Plane's list. Archived
  counts as deleted.

Why: Plane updates `last_activity_at` asynchronously after a write, so the stamp read straight
after a push may not include our own write yet. `wrote` lets a push finish without waiting and
re-reading, and stops our own writes showing up as remote changes on the next run. The 5-second
grace covers the one-second resolution of the `Date` header and the delay.

Accepted risk: a change someone else makes within 5 seconds after our push is mistaken for our
own echo. It shows up at the next change to that item, or with `pull ITEM -f`.

## Behaviour

L = changed locally since the last sync, R = changed remotely since the last sync.

### pull

| L | R | Action |
|---|---|---|
| no | no | nothing |
| no | yes | rewrite the file from Plane; update the records |
| yes | no | nothing (the local change waits for a push) |
| yes | yes | **REFUSE** as a conflict (see "Resolving a conflict") |

- A new remote item becomes a new file. If a different file is already at that path, the item
  is refused.
- A remotely deleted item: its file is removed and its records dropped, unless the file is
  changed locally, in which case the item is **REFUSED**. With `-f` the file is removed anyway.
- A locally deleted file of an item that still exists on Plane is restored (from Plane's
  version if it changed there, otherwise from the base copy).
- A file whose item exists on Plane but has no record (an interrupted first pull, say), in any
  of `pull`, `push` and `sync`: if it is identical to Plane's version it is recorded as synced;
  otherwise the item is **REFUSED**, and the message says how to take Plane's version or keep
  the file's text.
- `-f` replaces the local file with Plane's version for each item that is changed locally, and
  for every item named on the command line. With `pull`, it also settles a conflict and the unrecorded
  file above in Plane's favour, and removes the `.remote` file.

### push

Runs the relationship consistency pass first.

| L | R | Action |
|---|---|---|
| no | any | nothing |
| yes | no | send the changes; record `wrote`, the new hash and the new base copy |
| yes | yes | **REFUSE** as a conflict; `-f` overwrites Plane's item instead |

- Push sends only what differs from the base copy. List fields send adds *and* removes: a module
  removed from `modules:` removes the item from that module on Plane; a relation removed from
  the file removes that relation; labels and assignees are sent as the full new list. A cleared
  parent or date is sent as null. Plane removes every relation between two items in one call,
  so when any relation between a pair is removed, the ones still wanted are added again.
- Everything is checked before anything is sent: an unknown name, an empty title, an unknown
  priority and the other errors above mean nothing is sent for that item.
- The writes for an item are made in order: the fields, then module changes, relation changes,
  and comments. If one fails, the rest are not sent. The tool records exactly what reached
  Plane, reports `partly pushed (N of M writes)`, and the unsent remainder is still a local
  change for the next push. A started write is allowed to finish if the run is interrupted.
- With `-f` on a conflict, Plane has moved on from the base copy, so push sends the whole item
  (every field and the description, and makes modules, relations and comments match the file),
  and removes the `.remote` file.
- **New items:** a new local item is created on Plane. Its `id:` is written into the file
  immediately, so that an interrupted run never creates it twice; the file is then named
  `<IDENTIFIER>.md` and moved to its directory. Its modules, relations and comments follow. A
  relation of a new item is also added to the other items' local files, which could not name it
  before. New items are created before the other items are pushed, so that they can refer to
  each other. They are processed only when no `ITEM` is named. An `id:` of another project is
  an error; an existing comment id in a new item is an error.
- A locally deleted file never deletes anything on Plane. It produces a warning, and the next
  pull restores the file.
- An item that changed locally but was deleted or archived on Plane is **REFUSED** and nothing
  is sent; `-f` does not change that.

### sync

Runs the relationship consistency pass first. Then, for each item: pull it if only R, push it if
only L, report a conflict if both. New local items are created; deleted files and remotely
deleted items are handled as in `pull`. There is no `-f`.

### Relationship consistency

A relation is stored in both items' files: "A is blocked by B" is `blocked_by: [B]` in A and
`blocking: [A]` in B. The symmetric types (`relates_to`, `duplicate`) appear the same way in
both; `start_after`/`start_before` and `finish_after`/`finish_before` are each other's
inverse. The consistency pass keeps the two files in agreement, locally, before anything is
pushed. It makes no API calls.

For each relation entry that differs between a file and its base copy (added or removed):

- **The other item's file is unchanged on that relation:** apply the matching change to the
  other file (add or remove the inverse entry). That file is now locally changed and is pushed
  like any other local change.
- **Both files changed the same way:** nothing to do.
- **Both files changed and disagree** (A adds "blocked by B" while B removes "blocking A"):
  **REFUSE** both items, with a warning naming the items and the relation. Neither file is
  edited.
- **The other item has no local file:** nothing to do locally; Plane keeps both sides
  consistent and the change arrives on the next pull.

**Identical-sides rule.** When an item looks changed on both sides, the tool renders Plane's
current version in the file format. If it is byte-identical to the local file there is no
conflict: the item is recorded as synced and nothing is sent. This covers the effect of a push
on the other end of a relation (pushing A also moves B's `last_activity_at`, but Plane's B then
matches B's file), a run that died after writing a file but before recording it, and two people
making the same edit.

Accepted risk: if B also has an unrelated local edit in the same push, the identical-sides
check fails and B is refused as a conflict. The report says the relation written from A's push
is a likely cause, but it does not suggest `-f`, because the tool cannot tell this case from
someone else having edited B on Plane.

### Resolving a conflict

The tool never merges. It puts both versions on disk so that a person or an agent can merge
them as ordinary files, then records the result.

1. Every conflict refusal (from `pull`, `push` or `sync`) writes Plane's current version of the
   item, in the item file format, to `<IDENTIFIER>.md.remote` next to the item file, and records
   that version's `last_activity_at` (`conflict_seen`). The item file is not touched and nothing
   is sent. A later conflict on the same item overwrites the `.remote` file. The refusal names
   the item and the `.remote` file, shows what changed on each side as unified diffs, and gives
   the steps below. It does not suggest `-f`.
2. The person or agent edits `<IDENTIFIER>.md` until it holds both sets of changes, using the
   `.remote` file as Plane's side.
3. `plane-sync resolve ITEM` makes the `.remote` content the new base copy, sets `seen` to the
   recorded `conflict_seen`, clears it, and deletes the `.remote` file. Nothing is sent. The
   merged file is now an ordinary local change on top of Plane's version. `resolve` refuses an
   item with no conflict, and one whose item file or `.remote` file cannot be parsed.
4. `push` (or `sync`) sends it as usual. If the item changed on Plane again in the meantime,
   that is a new conflict and the steps repeat.

`-f` remains for when one side should simply win, but it discards the other side's changes; the
resolve route loses nothing.

### Dry run

With `-n`, a command runs exactly as it would for real up to each write, and prints the write
instead of doing it, each line starting `would:`. Nothing is written: no item files, `.remote`
files, file moves or deletes, no changes to the records, no calls to Plane other than reads,
and leftover temporary files are left alone. The one exception is the lock: a dry run takes and
releases it like every command, since it protects what the run reads.

It reports, one line per write:

- **files:** written (with a unified diff against the current file), created, moved, deleted,
  `.remote` written;
- **Plane:** each call it would make: method, path and the fields it would send;
- **refusals and conflicts:** exactly as in a real run.

Later steps see the earlier ones' results in memory, so `push -n` includes the edits the
relationship consistency pass would make to other files. The exit status is what the real run
would return.

## Records, atomic writes and the lock

### `.plane/config.yml`

Human-readable and human-editable, written by `init`. It holds no secrets.

```yaml
workspace: example-workspace
project: EXAMPLE
project_id: 1d10cbe5-1111-4222-8333-444455556666   # resolved by init
api_base: https://api.plane.so/api/v1
layout: status                                      # status | priority | due-date
```

`workspace`, `project`, `project_id` and `api_base` are required; an unknown key or an unknown
layout is an error.

### `.plane/meta.db`

Never edited by hand. It holds, for each item: its identifier and Plane UUID, `seen`, `wrote`,
the recorded hash, the base copy, and `conflict_seen` (empty when the item is not in conflict).
It also holds a lookup of names to UUIDs (states, labels, modules, users, items), refreshed on
every run that reads them. Items that are no longer listed are kept in the lookup, because
relations may refer to archived items. A `meta.db` written by an incompatible version is
refused.

### Atomic writes

- Each item's records are updated all together or not at all, so an interrupted run (Ctrl-C, crash,
  network loss) never leaves an item's records half-updated.
- Every file the tool writes (item files, `.remote` files, `config.yml`) is written to
  `.NAME.tmp` in the same directory, then renamed to `NAME`, so a reader never sees a
  half-written file. An item file is renamed into place before its records are updated.
- Leftover `.*.tmp` files from an interrupted run are never read as items, and are deleted at
  the start of the next run that is not a dry run or `status`.

### `.plane/lock`

An advisory lock, so that two runs never work on the same sync directory at once. It only
guards against other `plane-sync` runs; it does not stop anyone editing item files.

```
pid: 48213
started: 2026-12-01T11:26:48Z
```

- Every command except `info` takes the lock first, including read-only ones (`status`) and
  dry runs, by creating the file exclusively. It is removed when the run ends, including on
  error and on Ctrl-C.
- If the lock exists and that process is still running: **REFUSE**, naming the pid and start
  time. If a pid has been reused by an unrelated process, the lock looks live; the message says
  to delete `.plane/lock` by hand if no `plane-sync` is running.
- If the lock exists but that process is gone:
  - `started` more than 3 seconds ago: the lock is stale (left by a crash). The tool removes
    it, says so in one line, and takes the lock itself.
  - `started` 3 seconds ago or less, in the future, or unreadable: an error, with the lock left
    alone. It is too recent to be sure it is stale; running the command again a moment later
    resolves it.

## Requests, pacing and progress

Plane's rate limit is 60 requests a minute per API key. The tool paces itself from the
`X-Ratelimit-*` headers, waits for the limit to reset instead of failing, retries a request that
Plane rejected with HTTP 429 (up to 5 attempts, writes included, since a rejected write was not
carried out), and retries a read that failed with a network error or a server error (up to 5
attempts). It never retries a write otherwise.

A run first reads every item's change stamp (`last_activity_at`) in one request, and fetches
full details (fields, description, comments, relations, module membership) only for items that
changed remotely. A run in which nothing changed is one request.

**Progress** (`pull`, `push`, `sync`) goes to standard error. A run in which no item needs calls
to Plane (such as a no-change pull) prints none. Otherwise:

1. After the change stamps: how many items are on Plane and local, and how many are to be
   fetched or pushed, predicted with the same rules the run applies.
2. After the project's states, labels, modules and members: the expected number of requests and
   the **estimated total time** at the rate limit, noting that it is longer if Plane is slow.
3. `progress` lines: the item, `n` of the items that need calls, elapsed time and estimated
   time remaining. One before the first item, then at most one every 10 seconds, printed as an
   item starts. The remaining time is what the rate limit allows at best; after 10 items it is
   the longer of that and this run's average time per item times the items left.
4. `finished`, with the elapsed time.
5. Any request unanswered for 30 seconds is reported, and again every 30 seconds.

Every estimate says it is approximate and is rounded **up** to a full minute. It is only a
guide: it counts one write per pushed item, ignores changes the run itself causes to other
items, and cannot foresee Plane's response time.

## Plane API behaviour relied on

- **Rate limit:** 60 requests a minute per API key, reported in `X-Ratelimit-Remaining` and
  `X-Ratelimit-Reset` headers.
- **List:** all of a project's items can be listed in one request, each with its fields, its
  description and both timestamps. Archived items are listed too, marked as archived. Module
  membership is **not** on the item, so it must be read from each module.
- **`updated_at` vs `last_activity_at`:**
  - a comment added, edited or deleted moves `last_activity_at`, not `updated_at`;
  - a relation added or removed moves `last_activity_at` on **both** items, to the same
    timestamp, and not `updated_at`;
  - a module added moves `last_activity_at`;
  - a label change moves `last_activity_at`, not `updated_at`;
  - a child added under a parent does **not** move the parent's `last_activity_at`, so an item
    file records its own `parent:` and never a list of children;
  - `last_activity_at` is updated asynchronously after a write.
- **Comments:** each has creation and edit times and an HTML body. Deleted comments drop out
  of the list.
- **Relations:** an item's relations are returned grouped by type (`blocking`, `blocked_by`,
  `duplicate`, `relates_to`, `start_after`, `start_before`, `finish_after`, `finish_before`),
  with **no timestamps**. Removing a relation removes every relation between the two items.
- **Modules:** modules can be listed, and each module's members read separately.
- **Description:** HTML only; the API has no markdown field.
