---
title: Terminal
description: A shell, Claude Code or Codex in the web panel, in a workspace of your own that keeps running when you close the page.
eyebrow: Configure
---

> **In plain words:** a command window in your browser, on a private workspace of your own, that keeps running when you close the page. Mostly for people who already use tools like Claude Code. See [Help with code](/eggy/everyday/coding/) for the gentle version.

The terminal gives each person a shell in the web panel, under **Extensions → Terminal**. Use it to run Claude Code or Codex for an hour, work in a repository by hand, or look inside an agent run. Terminals keep running when you close the page, lock your phone or restart Eggy. When a program is waiting for you, it shows up in **Needs you**.

Without this section there is no Terminal page, no terminal route, no background process and nothing in any model request. Eggy has no tool that types into a terminal: terminals are for you, not for Eggy.

## Turn it on

In the panel, open the **Terminal** card under **Customize → Extensions**, switch on **Enable terminals**, save, and restart Eggy. The card says **Running** once terminals are offered.

Or in `config.yaml`:

```yaml
terminal:
  enabled: true
```

Terminals need two things:

- **Linux and a passing sandbox check.** Terminals use the same Landlock sandbox as the Agent Runner's bash, plus their own startup check. If either check fails, terminals stay off and the server log says why. On macOS, run the image (`make smoke` or `docker run`) to use them.
- **`EGGY_ENCRYPTION_KEY`.** Each person's workspace folder is named with it, so config refuses `terminal.enabled` without it.

## Spaces

A space is a folder in your workspace, and each terminal starts in one. There are two kinds:

- **Folders you make.** Use **+** in the sidebar and give it a name: lowercase letters, digits, `.`, `_` or `-`, up to 48 characters. **Delete folder and its files** in the space's menu removes it and stops its terminals.
- **Repositories.** Every repository under `repositories:` in config is a space for every person. Eggy copies it in automatically the first time you open the page, and a repository added later appears without a reconnect. While it is being copied the space says **Copying from GitHub...**.

Start a terminal from a space's **+** menu: **Shell**, **Claude Code** or **Codex**. Your shell is zsh if you have a `~/.zshrc`, and bash otherwise. If Claude Code or Codex is not installed yet, the terminal shows the one-line command to install it into your home, then leaves you at a shell.

### Repository spaces

Eggy keeps one read-only copy (a mirror) of each repository, fetched with **your** GitHub token from [My settings → GitHub token for Agent Runner](/eggy/configure/agent-runner/#give-it-a-github-token). Your space is a normal git clone of that mirror:

- `git pull` and `git fetch` work, with no credential in the terminal.
- `git push` does not. A terminal cannot ship anything. To ship a change, start an [agent run](/eggy/configure/agent-runner/).
- **Fetch from GitHub** in the space's menu updates the mirror from GitHub, then fetches it into your copy. It never merges, because the working copy is yours. If the first copy failed, this is also how you retry it.
- A repository removed from config leaves its folder as an ordinary space.

If a copy fails, the space says why. The most common reason is the token. Eggy tells you when GitHub refused the repository to your token, or when you have no token connected. For a private repository in an organization, a fine-grained token must have that organization as its resource owner, and the organization may need to approve it.

### Agent runs in a space

Runs you started on a repository are listed under its space, with their state: **Queued**, **Running**, **Waiting for you**, **Publishing**, and so on. **Open a shell in this run's checkout** starts a terminal in the run's working folder, so you can look at what the agent did or take over while it waits for you. Avoid editing while the run is still working.

## Your workspace

Each person has one workspace, shared by their terminals and their agent runs:

- **`home/`** holds your logins, tools and caches. Run `claude login` or install a CLI once and it is there in every terminal, and in your agent runs too. Programs you install into `~/.local/bin` are found in every shell, but never replace the system's `bash` or `hc`.
- **`ws/`** holds your spaces.
- **`runs/`** holds your agent runs' checkouts.

Each person's programs run as their own Linux user, so one person cannot read another's files, see their terminals or type into them.

## On a phone

The Terminal page opens on **Needs you**, followed by the rest of your terminals. A terminal on a phone has a key bar (esc, ctrl, alt, tab, arrows, ^C) and **Compose**. Compose opens a normal text field with autocorrect, dictation and paste, and sends the text followed by Enter.

## What it needs you for

Claude Code reports when it is waiting for you or has finished. Eggy installs two small Claude Code hooks for this in your home, and you can delete them. Terminals waiting on you appear in **Needs you** on the home page and at the top of the Terminal page, together with agent runs waiting for an answer. A program without such a hook simply shows no status.

## What survives

| Event | Your terminals |
| --- | --- |
| Closing the page, losing the connection | Keep running. Opening one again shows its current screen. |
| `/restart`, a config change, safe mode | Keep running. |
| Redeploying the container | Stop. Your files and logins in the workspace stay on the volume. |

## Security

- Terminals run in the sandbox: they can reach the internet over HTTPS and HTTP, and cannot read Eggy's data, config or secrets.
- No Eggy credential reaches a terminal: no GitHub token, no model key, no Google grant. The GitHub token is used only by Eggy itself, outside the sandbox, to fetch the mirror.
- Claude Code's own permission mode inside a terminal is yours to choose, as on your laptop.

See the [security model](/eggy/operate/security/) for the full boundary.

## Turning it off

Switch it off in the same card and restart. The Terminal page disappears. Your workspace stays on the volume and comes back when you turn terminals on again.

## Cost when disabled

Nothing. With the section absent or `enabled: false`, no route is served, no process or goroutine runs, and no terminal probe runs at startup.
