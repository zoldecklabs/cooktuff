---
name: cooktuff-memory
description: Project memory kept with the cooktuff command line. Use when you start work in a project, before you decide something that may already be decided, and after a decision, a discovered convention, a non-obvious fact, or a gotcha.
---

# Project memory

Memory holds what the code, the git history, and the instruction files cannot tell you.
Read it before you work. Add to it when you learn something that a later session needs.

## When you start work

1. Run `cooktuff memory list`. Each line is: id, layer, type, description.
2. Read every entry that looks relevant: `cooktuff memory show <id>`.
3. Before you assume that nothing is recorded, and before you decide something that may already be decided, search: `cooktuff memory search <words>`.

## What belongs

Save only what the code, the git history, and the instruction files cannot tell:

- A decision, with its reason.
- A convention that is not written anywhere else.
- A fact about the environment of the project.
- A gotcha that the fixed code does not show.

Do not save:

- Anything that the code or the history already shows.
- Task progress, or a summary of what you just did.
- Secrets or credentials. Never.
- A rule that must always apply. That goes in `AGENTS.md`.

## How to write an entry

Give `--type` one of these:

- `decision`: state the choice and the reason. Name the options that lost.
- `convention`: state the rule and where it applies.
- `fact`: state one thing that is true about the project or its environment, and how you know it.
- `gotcha`: state the symptom, the cause, and what to do.

`--title` names the subject; the id comes from it.
`--description` is the one line in `cooktuff memory list`. Write it so that a later agent can decide from it alone whether to read the entry.
The body holds the rest. One subject per entry.

## Save, update, supersede, remove

Search before you save. Save a new entry only when nothing is recorded. Otherwise:

- An entry is incomplete or its wording is wrong: update it.
- A decision was replaced: save the new decision with `--supersedes <id>`. The old entry and its reason are kept, and it leaves the list.
- An entry is simply wrong: remove it.

```sh
cooktuff memory save --title <title> --description <line> --type <type> [--tag <tag>]... [--supersedes <id>] [--body <text>] [--force]
cooktuff memory update <id> [--title <title>] [--description <line>] [--type <type>] [--tag <tag>]... [--no-tags] [--body <text>]
cooktuff memory remove <id>
```

- The body comes from `--body`, or from stdin when `--body` is absent.
- `save` refuses when a similar entry exists. Read that entry. Update it, or pass `--force` when yours is about something else.
- In `update`, `--tag` replaces all tags and `--no-tags` removes them. A flag that you leave out keeps its value.

## Find

```sh
cooktuff memory list [--type <type>] [--tag <tag>] [--all]
cooktuff memory search <words> [--type <type>] [--tag <tag>] [--all]
cooktuff memory show <id>
```

`--all` also shows superseded entries. Every subcommand accepts `--json`.

## Layers

- Shared entries are for the team. They are files in the repository and are committed.
- Personal entries are for this user only and stay on this machine.

Pass no layer flag, so the entry goes to the default layer. Pass `--shared` or `--personal` only when the user asks for that layer.
Never copy a personal entry into the shared layer unless the user asks.

## Review pass, only when the user asks

1. List everything: `cooktuff memory list --all`. Read each entry with `cooktuff memory show <id>`.
2. Merge duplicates: update the better entry, then remove the other.
3. Supersede the decisions that were replaced. Remove the entries that are wrong or that the code now shows.
4. Report what you changed: each id and what you did to it.
