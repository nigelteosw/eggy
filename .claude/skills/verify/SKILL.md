---
name: verify
description: Verify a change to Eggy's web panel in a real browser before calling it done. Use after any edit under website/ (or to a panel route it draws), before committing, opening a PR, or saying a UI change works.
---

# Verify the web panel

Unit tests render markup; they cannot see a flash, a clipped menu or a field
under the keyboard. This runs the built panel in headless Chrome and does.

## 1. Build and start a throwaway panel

```sh
make build
cd website && bun run panel 8099     # in the background; ready when it prints "Panel ready"
```

It runs `bin/eggyd` in a temporary home with a scripted model and demo data.
It does not read the checkout's `.env`. Never point the audit or the screenshots at a
real deployment: they type in fields, open menus and send a message.

The binary embeds the web build, so **rebuild and restart the panel after
every edit**. Stop only the panel you started.

## 2. Audit, then look

```sh
export EGGY_AUDIT_USER=demo EGGY_AUDIT_PASSWORD=demo-panel-password
EGGY_AUDIT_SEND=1 bun run audit:mobile http://localhost:8099 390
bun run screens http://localhost:8099 <outdir> phone
```

- `audit:mobile` must exit 0. It covers every view, Customize tab, settings
  section and running extension: overflow, hit areas, field sizes, spilled
  text, load shift, redrawn messages, keyboard cover, unreachable menus and
  page scroll. `EGGY_AUDIT_SEND=1` adds the check that sends a message.
- `screens` must exit 0, and then **open the images** of the screens the
  change touches, in both themes, with their `-keyboard` versions and
  `drawer`. The audit does not know what looks wrong.
- A change to shared CSS or a shared component also needs `tablet` and
  `desktop` (leave the size out for all four).

For before and after, keep a copy of the old binary and start a second panel
with `EGGYD=/path/to/old/eggyd bun run panel 8098`.

## 3. The rest

```sh
cd website && bun run test && bun run build
```

## Reading a failure

- Fix the cause in the shared layer when more than one screen reports it.
- If the checker is wrong, fix the checker and say so. Never skip a screen or
  raise a limit to get a pass.
- A new screen or extension is picked up from the routes, `SECTIONS` and
  `EXTENSIONS`. Anything reached another way is added to `auditScreens`.

## What this cannot show

The keyboard is a simulated visual viewport in Chrome, not iOS Safari. The
extensions that need Linux, a key or a repository (terminal, EggyFlow, agent
runner) are off in the demo panel, so their pages are not opened. Say so when a
change depends on either.
