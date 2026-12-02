---
name: plane-sync
description: Read and change Plane work items as local markdown files with the plane-sync CLI. Use whenever the task involves Plane or the project board, including finding what to work on, reading or searching items (such as ABC-21), changing state, priority or other fields, adding a comment, creating an item, linking items, or resolving a sync conflict.
---

# plane-sync

plane-sync copies Plane work items to markdown files and back. To work with the
board, read and edit those files; plane-sync does the talking to Plane. It
refuses to overwrite when both sides have changed.

## Start

- `plane-sync info` shows where the item files are (`sync dir`). They are
  usually outside your code directory, so use full paths. You normally need no
  `--dir`: `PLANE_SYNC_DIR` in the project's `.env` sets it. If `info` says
  there is no `.plane/`, ask the user before running `init`.
- `plane-sync pull` gets the latest from Plane. Run it before reading or
  editing. The first pull of a large board can take over 20 minutes: run it in
  the background, without a timeout. If interrupted, run it again. Later pulls
  are quick.
- A run that has items to transfer reports on stderr: `estimated time`, then
  `progress` lines (`n`, `of`, `remaining`) about every 10 seconds or less often,
  and `finished`. Estimates are approximate, rounded up to the minute, and can
  be well short when Plane is slow. `still waiting for Plane` every 30 seconds
  means a request is slow, not that the run is stuck: leave it running.

## Read

There is one file per item, named `ABC-21.md`, in a subfolder of the sync dir
chosen by its state (or priority or due date, depending on the layout). Search
the whole sync dir with grep. Files move between subfolders when items change,
so find them again by name after `pull`, `push` or `sync`.

## Change items

1. `plane-sync pull`
2. Edit the files.
3. `plane-sync status --diff` shows your changes (no calls to Plane).
4. `plane-sync push` changes the real, shared Plane board.

Do not run `push -n` first as a routine. A dry run reads from Plane just as a
real push does, so doing both doubles the time and the API quota, and it
reports no more than `push` itself (which refuses on conflicts and unknown
names, and sends nothing for an item it refuses). Use `push -n` only when you
are unsure what a push will do, such as a large or unfamiliar change.

To send only some items: `plane-sync push ABC-21 ABC-22`. `plane-sync sync`
does a pull and a push together; it also takes `-n`.

## File format

```markdown
---
id: ABC-21
title: Fix interval prefix parsing
state: In Progress
priority: high            # urgent | high | medium | low | none
labels: [defect, cli]
modules: [Some module]
assignees: [alice]
parent: ABC-10            # leave the line out for no parent
blocked_by: [ABC-5]
blocking: []
start_date: 2026-01-20    # YYYY-MM-DD; may be left out
target_date: null         # the due date
---

# Description

Markdown.

# Comments

## 2026-01-15 09:15 · alice · c-7f3a9e
An existing comment.

## new
A comment you are adding.
```

- To comment, add a `## new` block at the end, under `# Comments`. Push
  replaces that heading with the date, author and id.
- You may edit an existing comment's text; keep its heading as it is. Removing
  the block does not delete the comment.
- Names (states, labels, modules, users) must already exist in Plane. Copy
  them from other item files. For an unknown name, push sends nothing for that
  item and lists the known names.
- Other relation fields: `relates_to`, `duplicate`, `start_after`,
  `start_before`, `finish_after`, `finish_before`. Edit either item; `push`
  (or `plane-sync fix-relationships`) updates the other item's file.
- Any other front matter field is an error, including cycle, estimate, links
  and attachments, which are not supported yet.
- Do not change the `id` of an existing item. Never edit anything in `.plane/`.

## New item

Create a `.md` file anywhere in the sync dir, with any name and no `id`:

```markdown
---
title: Short summary
state: Todo
priority: medium
---
Description in markdown.
```

Only `title` is required. Run `plane-sync push` with **no** item names (naming
items skips new files). The file then gets its id and is renamed. Markdown
files that do not start with front matter containing a title are ignored.

## Conflicts

`CONFLICT` or `REFUSED` means that item was not transferred (other items may
have been). For a conflict, Plane's version is saved beside your file as
`ABC-21.md.remote`:

1. Edit `ABC-21.md` so that it holds both sets of changes. Leave the
   `.remote` file alone.
2. `plane-sync resolve ABC-21`
3. `plane-sync push ABC-21`

For other refusals, do what the message says, or ask the user.

## Be careful

- `-f` (`--force`) discards the other side's changes: `push -f` overwrites
  Plane, `pull -f` overwrites your file. Ask the user before using it.
- plane-sync never deletes anything on Plane. Deleting a file does not delete
  the item; the next pull restores it. To drop work, change its state (for
  example to a cancelled state).
- Check the exit status: `0` means everything requested was done; anything
  else means something was not, so read the output.
- Only one plane-sync can use a sync dir at a time. If it is locked, wait and
  try again.

## HTTP 403 with an HTML page

Plane's own errors are JSON. A 403 that comes back as an HTML page is Cloudflare
(a firewall in front of Plane) rejecting the request body, not a plane-sync bug
and not a problem with the item's fields. Other writes, such as comments, may
still succeed. One observed trigger (it is not a complete rule, and other
items on the board contain curl commands) is `curl` or `wget` followed by a URL
when the command is the first thing in a paragraph, list item or code block,
even inside backticks. The same command after other text on the line (such as
`$ curl ...` or `Run: curl ...`) passed in a test. Plain SQL passed.

- Do not retry unchanged.
- Reword the text that is blocked, for example by describing the command in
  words ("download the December file from example.com, path /a/b.csv"), and
  push again. Do not use encodings or tricks to hide it from the firewall.
- To find the trigger without creating anything, send a test `POST` of the
  suspect text with a blank `title`/`name`: Plane then answers 400 JSON
  ("may not be blank") if the text got through, and the firewall answers 403
  HTML if it blocked it. Ask the user before sending test requests.
