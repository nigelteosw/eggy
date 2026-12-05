---
title: Help with code
description: The Agent Runner and the Terminal, explained for people who don't write code and for those who do.
eyebrow: Everyday guide
---

Eggy has two features for working on software. You only need them if you, or your team, work on code kept on GitHub.

## Agent Runner: "make this change for me"

Describe a change in a sentence or two, like "fix the typo on the pricing page" or "add a dark mode button", and pick the project. Eggy works on it in the background, tests it the way the project says it should be tested, and then **proposes** the change on GitHub as a *pull request*, which is a request for a person to look at the change and accept it.

Eggy never accepts its own proposal. A person always reviews it. If Eggy has a question while it works, it shows up in **Needs you**, and you answer on the run's page.

You start a run from **Extensions → Agent Runner**. Eggy cannot start one by itself.

Before your first run you need to give Eggy a **GitHub token**, a key from GitHub that lets Eggy work on your projects. Whoever looks after Eggy can help you make one. You paste it under **Settings → My settings**, in **GitHub token for Agent Runner**, and only you can see it.

Technical details: [Agent Runner](/eggy/configure/agent-runner/).

## Terminal: a computer inside Eggy

The terminal is a command window in your browser, on a private workspace of your own. It is mainly for people who already use tools like Claude Code or Codex, and want them running somewhere that keeps going when they close their laptop or lock their phone.

- Each project Eggy knows about is already there as a folder.
- When a program in a terminal needs you, the terminal shows up in **Needs you**.
- On a phone there is a row of extra keys, and a **Compose** button so you can type or dictate a whole line comfortably.

Nothing in a terminal can publish changes to GitHub. That always goes through an Agent Runner run, with a person reviewing.

Technical details: [Terminal](/eggy/configure/terminal/).

## Needs you

Both features put things that are waiting on you in one list, **Needs you**, on the home page: a run with a question, or a terminal waiting for an answer. Check it like an inbox.
