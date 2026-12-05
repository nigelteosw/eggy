---
title: Introduction to Eggy
description: A private, self-hosted assistant for you and the people you choose, connecting conversation, tools, memory and trusted integrations.
eyebrow: Get started
---

Eggy is a self-hosted personal assistant written in Go. One `eggyd` server serves an authenticated web chat and, when configured, Telegram and Discord. It routes each turn to a configured model, keeps durable context, and exposes a deliberately bounded set of tools.

## Start here

- **Just want to use Eggy?** Someone has set it up for you. Read the [Everyday guide](/eggy/everyday/what-is-eggy/): no technical background needed.
- **Setting up or running Eggy?** Carry on below, then see *Configure* and *Operate* in the sidebar.

> **Private by design.** One Eggy serves a few people you name. Each has their own account, with private conversations, memory, reminders and approvals. It is not a public chatbot or a hosted multi-tenant service.

## Get started

### 1. Build Eggy

Eggy requires Go 1.26 and Bun. Clone the repository, then build the embedded web application and daemon.

```sh
git clone https://github.com/nigelteosw/eggy.git
cd eggy
make build
```

### 2. Configure your instance

Copy the example files, set a model provider key, and choose either a Telegram owner or a web-only owner.

```sh
cp config.example.yaml config.yaml
cp .env.example .env
```

Secrets stay in environment variables or `.env`; `config.yaml` contains only names and non-secret settings.

### 3. Start the daemon

```sh
EGGY_CONFIG="$PWD/config.yaml" ./bin/eggyd
```

For a persistent hosted instance, continue to [Deploy on Railway](/eggy/get-started/deploy-railway/).

## What Eggy can do

- Serve [several people](/eggy/configure/accounts/), each signing in to their own private account.
- Hold direct conversations in web chat, Telegram and [Discord](/eggy/configure/discord/) DMs, including images and PDF files, when the active model can read them.
- Take a correction mid-task: a message sent while a turn is running [steers it](/eggy/use/long-turns/) instead of queueing behind it.
- Switch among configured model aliases, and browse a provider's live catalog to add one.
- Remember successful conversation turns in an embedded SQLite database, and curate durable memory in Markdown you can read and edit.
- Inspect configured GitHub repositories without changing them.
- Reach the open web with Tavily search and page extraction.
- Work across Gmail, Calendar, Drive, Docs, Sheets, and Contacts on one Google grant.
- Connect trusted MCP servers over Streamable HTTP or stdio.
- Create, review, and cancel exact and recurring schedules for agent turns or deterministic reminders.
- Check in on its own, on a [self-paced heartbeat](/eggy/configure/automation/) driven by a watch list, and speak only when there is something to say.
- Load [reviewed procedural skills](/eggy/use/skills/) from local Markdown files.
- Show you [every turn as it actually ran](/eggy/use/traces/) — the prompt behind each model call, the arguments and output of each tool call.
- Install reviewed skills and remote MCP servers from a [marketplace](/eggy/configure/marketplace/).
- Log spending by chat or receipt photo with [Finance](/eggy/configure/finance/).
- Make a change in an allowed repository and open a pull request for a person to review, with the [Agent Runner](/eggy/configure/agent-runner/).
- Give each person a sandboxed [Terminal](/eggy/configure/terminal/) in the panel for a shell, Claude Code or Codex, which keeps running when the page closes.
- Answer questions about itself and change your own settings when you ask.
- Be repaired from the browser when its own config will not load ([safe mode](/eggy/operate/safe-mode/)).

## How Eggy works

```text
Web chat / Telegram
        │
        ▼
   HTTP + event queue
        │
        ▼
  conversation service ──► model provider
        │                       │
        └──── bounded tools ◄───┘
                  │
        MCP · repos
                  │
                  ▼
          durable /data home
```

The core knows only provider-neutral ports. Concrete model, channel, repository, scheduler, memory, and MCP implementations live in adapter packages and are composed at startup.

## Deliberate boundaries

Configured repositories are trusted inputs. Eggy's repository tools are read-only. The one way anything reaches GitHub is an Agent Runner run that a person started: it pushes one branch and opens one pull request, and Eggy has no way to approve, merge, tag or force-push. Terminals cannot push at all.

Native tools declare whether they write, and `/mode normal` — the default — lets the reads run while everything that writes asks you first. `/mode strict` asks about all of it; `/mode auto` asks about none. Adding an MCP server to configuration is a trust decision of its own, so its tools run without asking until you name them under that server's `require_approval`.

A capability that is not configured costs nothing at runtime: no tool schema on any model call, no store, no background loop, no HTTP route. The features listed above are what Eggy *can* have, not what every instance pays for.

## Quick links

- [The Everyday guide](/eggy/everyday/what-is-eggy/)
- [Run Eggy locally](/eggy/get-started/quickstart/)
- [Configure model providers](/eggy/configure/model-providers/)
- [See the whole tool catalog](/eggy/use/tools/)
- [Understand the security model](/eggy/operate/security/)
- [Read the architecture](/eggy/project/architecture/)
