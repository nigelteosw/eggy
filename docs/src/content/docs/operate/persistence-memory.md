---
title: Persistence and memory
description: Understand every durable artifact in Eggy's home and what survives restarts, clears, and redeploys.
eyebrow: Operate
---

Eggy resolves one home directory before loading configuration. An explicit `--home` wins, then `EGGY_HOME`, then the directory containing `EGGY_CONFIG`, and finally `~/.eggy`. The container image sets `EGGY_HOME=/data`, so a Docker or Railway deployment keeps its volume at `/data`. A `config.yaml` without `data_dir` keeps its artifacts in the directory it lives in.

## Home layout

| Path | Contents |
| --- | --- |
| `config.yaml` | Startup configuration |
| `.env` | Local secrets |
| `SOUL.md` | Eggy's identity and voice, shared by every account; absent until someone writes it |
| `accounts/<id>/memories/USER.md` | That account's context |
| `accounts/<id>/memories/MEMORY.md` | That account's curated durable memory |
| `accounts/<id>/memories/WATCH.md` | That account's heartbeat watch list |
| `memories.migrated/` | The pre-accounts documents, kept as rollback after a migration |
| `eggy.db` | Every machine-managed record: conversation and thread memory, traces, runtime selections, usage, approvals, schedules, encrypted OAuth grants, account credentials, browser sessions, and web sign-in links |
| `skills/` | Reviewed procedural Markdown skills |
| `runs/` | Bounded read-only repository checkouts |
| `logs/` | `gateway.log` and `errors.log` with secret redaction |

Owned subdirectories are secured to mode `0700`; managed files use restrictive permissions.

## Built-in defaults

`SOUL.md`, `USER.md`, `MEMORY.md`, and `WATCH.md` are created on first write, never on boot. Until then — and whenever a file is emptied or cannot be read — Eggy uses a built-in default in its place: its own soul, and an empty document for the rest. The default is never copied into your files, so an improved built-in soul reaches every deployment that has not written its own, and deleting `SOUL.md` (or saving it empty) is how you reset it. An unreadable file is logged and never fails a turn; a write to one is refused rather than overwriting it.

## Soul

`SOUL.md` is who Eggy is: tone, directness, personality. It rides in every turn, capped at 4 KB, and cannot override the hard runtime policy. Three ways change it, all writing the same file:

- **Settings → Soul** in the web panel, with a reset to the built-in soul.
- **Asking Eggy.** "Be terser" or "stop using exclamation marks" makes Eggy rewrite `SOUL.md` through its `memory` tool and tell you what it changed.
- **Editing the file** in the home directly.

`/soul` on Telegram shows the current soul. It is shared: a change made by one person changes Eggy for everyone.

Machine-managed records are all in `eggy.db`, which is what "SQLite for everything machine-managed" means in practice: one file to back up, one place a record can be, and one transaction behind a change. A home written before that consolidation also holds `state.json`, `cron/`, and `auth.json`. The first boot of a build that has it imports each one inside a single transaction and then renames the source aside as `state.json.migrated`, `cron.migrated`, and `auth.json.migrated`. The import is recorded, so later boots skip it; an interrupted import is retried whole rather than half-applied, and a source left behind by a crash between the commit and the rename is archived on the next boot instead of imported twice.

Records written before accounts existed carry no account until a boot names one: the single owner on a legacy deployment, or `migration_owner_id` on one converted to accounts. The mapping is recorded and a conflicting retry is refused; the pre-accounts `memories/` directory is copied under that account, verified, and archived as `memories.migrated/`. A build from before accounts refuses the upgraded database.

To roll back to a build from before the consolidation, stop the daemon, rename the `.migrated` artifacts back to their original names, and start the older binary. It reads those files and ignores the tables, so nothing has to be exported. Anything written since the migration lives only in `eggy.db` and will not be there.

Two record families in `eggy.db` are worth naming because their authority is
narrow. **Credentials and sessions** — password hashes, the generation that
invalidates them, browser sessions, and `/web` sign-in links — answer *who may
sign in*; account *membership* is the `accounts:` list in `config.yaml`, and a
row without a list entry is nobody. **Per-account settings** — the selected
model, reasoning effort, thinking visibility, whether Eggy says what it
noted, approval mode, watch list, and schedules — are the calling account's own rows, effective immediately across
both Telegram and the web, and a new account starts from the deployment
defaults rather than anyone's preferences. Provider keys, model aliases, and
the sealed connection grants are shared records, not per-account ones.

## What Eggy notes

Eggy saves to `USER.md` and `MEMORY.md` as it goes — a preference you state, a
correction, a decision, what a recurring task already covered, anything you ask
it to remember — without asking first or saying so in its reply. Instead, a
reply after which something was saved ends with one short line drawn by Eggy
itself, not the model, from the writes that actually succeeded:

```
📝 Noted: Prefers amounts in SGD · Forgot: Lives in Penang
```

So you can see what was kept and correct it on the spot. `SOUL.md` and the
watch list never get a line. Switch it off under **Settings → Model & when Eggy
asks → Say what Eggy noted**, or just ask Eggy to stop.

## A first conversation

While a person's `USER.md` is still empty, each of their turns carries a short
note telling Eggy it doesn't know them yet: do what they asked first, then get
to know them one question at a time — what to call them, what they'd like a
hand with, anything worth keeping in mind — saving the answers to `USER.md`.
The first thing written there ends it, so it costs nothing once Eggy knows
someone, and a person who would rather skip it says so once and Eggy records
that. Emptying `USER.md` starts it again. Schedules and check-ins never run it.

## Conversation memory

Successful direct turns persist user and assistant messages in embedded SQLite. Failed model calls and non-conversation paths do not become successful history.

`/clear` removes recent conversation history for that conversation. It does not delete `SOUL.md`, owner memory files, or other durable memory.

The model can call `recall_conversation` explicitly. Recall is bounded to ten results and is never silently injected into every prompt.

Within one turn, the live window is governed by a context budget rather than a step cap: work the loop itself produced can be folded into a checkpoint, while the instructions, durable context, the request, and any steering are preserved. See [Long turns, steering, and stopping](/eggy/use/long-turns/).

Turn traces live in `eggy.db` too, bounded by `tracing.keep_turns` and `tracing.retention` — see [Reading traces](/eggy/use/traces/). Images a model [draws](/eggy/use/models/#generated-images) are stored with their turn's trace and pruned with it; the conversation keeps only a reference.

## Schedules and skills

Exact and five-field cron schedules live in `eggy.db`. A schedule can run a read-only agent turn or deliver a deterministic message without a model call.

One `schedule` tool covers the subject: `action=list` reports what exists, `action=create` takes an instruction plus either `cron` (recurring) or `at` (one-time RFC3339), and `action=cancel` removes one by id. So a schedule created in conversation can be reviewed and taken back there too. The web panel lists the same schedules and cancels them; creating one stays conversational. The unprompted allowlist grants only `schedule:list` — a heartbeat may see what else is due, but may not change it, and on that turn the tool is described to the model with the list action alone.

Skills are local Markdown procedures. The prompt receives only skill summaries; the model loads full instructions by exact name with `skill_read`. A skill cannot grant a tool or bypass policy, and changing one takes effect on the next turn without a restart. See [Skills](/eggy/use/skills/) and [Schedules and heartbeat](/eggy/configure/automation/).

## Backups

On Railway, back up the mounted `/data` volume. Keep `EGGY_ENCRYPTION_KEY` alongside your secret-management backup: the encrypted OAuth records are not usable without it.

A backup has two halves, and both are needed:

- **`eggy.db`**, the machine-state authority. It runs in WAL mode, so copying the file alone while the daemon is running can capture a torn database. Either stop the daemon and copy `eggy.db`, or take a consistent snapshot with `sqlite3 /data/eggy.db ".backup /path/to/eggy-backup.db"`, which is safe against a running writer. Restore by stopping the daemon and putting the file back at `/data/eggy.db` — remove any leftover `eggy.db-wal` and `eggy.db-shm` beside it first.
- **The owner's own files**: `config.yaml`, `.env`, `SOUL.md`, `memories/`, and `skills/`. These are ordinary text; copy and restore them as files.

A restore is complete when the daemon starts and `/status` reports the approval mode you expect. `EGGY_ENCRYPTION_KEY` is not in either half — restoring a database without it leaves the OAuth grants unreadable, and re-authorizing each provider is the only repair.
