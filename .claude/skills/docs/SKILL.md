---
# generic: copy to any Invoke-Build repo
name: docs
description: Where documentation lives and how pages link to each other (README showroom, docs/ manual, folder READMEs, Up and See also links, generated pages via templates, the generated ansible-provider skill). Use when writing or moving any .md, or deciding where new knowledge goes.
---

## When to use

Whenever you add, move or edit a `.md` file, or have learned something that should be written down.

## Steps

1. **Pick the home for new knowledge:**
   - A measured fact about Terraform, OpenTofu, ansible-runner or the container engine: an experiment under `docs/experiments/NN-<name>.md`, with versions, exact commands and pasted output.
   - Research and design decisions: `docs/research/`.
   - Rules for agents and contributors: `CLAUDE.md`.
   - Anything a user of the provider needs: `docs/` (through schema descriptions, `examples/` or `templates/`) or the README.
2. **README is the showroom, `docs/` is the manual.** The GitHub README sells and orients the reader; `docs/` explains. Badges, banners and HTML go only in the GitHub README, never in `docs/index.md` (the Terraform Registry sanitises them).
3. **Every nested folder has a short README** listing what it contains, one line per item.
4. **Every hand-written `.md` under `docs/` gets an `Up:` line** linking to its parent page, right under the H1. Exception: pages generated for the Registry (`docs/index.md`, `docs/resources/`, `docs/data-sources/`, `docs/actions/`, `docs/list-resources/`, `docs/functions/`, `docs/ephemeral-resources/`) carry none, because their relative links may not resolve there.
5. **Generated pages are never edited.** That covers the tfplugindocs pages above and `.claude/skills/ansible-provider/SKILL.md` (rendered from them by `tools/genskill`). Change the schema descriptions, `examples/` or `templates/`, then run `Invoke-Build Docs` (or `make docs`).

## Stop and ask when

- The right home for the knowledge is unclear, or it would duplicate an existing page.
- A change would move or delete a page that other pages link to.

## Report

Use the report-template skill. List each page added or moved and where its `Up:` line points.
