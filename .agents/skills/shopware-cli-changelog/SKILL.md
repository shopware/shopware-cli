---
name: shopware-cli-changelog
description: Use when writing release notes for a shopware-cli release from a GitHub release link or pasted release-drafter output. Reads every PR, classifies changes into breaking, added, changed, deprecated, fixed and maintenance, asks about open details, and drafts notes from a fixed template.
---

# shopware-cli release notes

**Only write what you can verify.** Every statement must come from the release,
a PR description, its labels, or a linked issue. Never guess a command name, a
value, a date, a reason, or a migration step. If something is unclear or
missing, don't fill the gap yourself: ask the user, using the wizard in step 3.

## 0. Get the input

If the user hasn't provided input yet, ask for one of these:

- **a link to a GitHub release** (e.g.
  `https://github.com/shopware/shopware-cli/releases/tag/0.1.1`), or
- **a pasted list of changes**: the release-drafter output with 🚀 Features / 🧰
  Maintenance groups, commit SHAs and PR links.

The release has already been tagged, so its version is fixed. Never suggest or
change a version number.

- **From a link:** read the release with
  `gh release view <tag> --repo shopware/shopware-cli --json tagName,name,body`.
  If `gh` isn't available, fetch the page with WebFetch. The version is the tag,
  written exactly as it appears (semver, e.g. `0.1.1`).
- **From a pasted list:** if the user didn't say which version it is, ask for it
  in the wizard (step 3).

Don't fetch other releases to use as a style reference. The template below is
the reference.

## 1. Gather the facts (never write from commit titles alone)

- For every PR in the list, read its description and labels. Prefer
  `gh pr view <n> --repo shopware/shopware-cli --json title,body,labels,closingIssuesReferences`.
  If `gh` isn't available, use WebFetch one page at a time, because fetching
  several GitHub pages at once gets rate limited.
- In each description, look for sections named **Breaking changes**,
  **Deprecations**, **Migration**, or **Upgrade notes**. A section counts only
  when it describes an actual change. One that says "None", "N/A" or is empty
  doesn't count.
- Treat a change as breaking when any of these is true: the commit has a `!`
  (e.g. `fix(proxy)!:`), the PR has a `breaking` label, or the description has a
  breaking-changes section.
- Treat a change as a deprecation when any of these is true: the PR links an
  issue labelled `deprecation`, the PR has a deprecation label or section, or it
  adds deprecation warnings or notices.
- **Removal date for a deprecation:** we don't announce removals by version. We
  use a date.
  - Every deprecation has a sub-issue of
    [#1859](https://github.com/shopware/shopware-cli/issues/1859), labelled
    `deprecation` and usually linked from the PR description. Its **Target
    date** issue field is the source of truth for the removal date, because a
    date can be extended later. Read it the same way the deprecation reminder
    does:

    ```bash
    gh api /repos/shopware/shopware-cli/issues/<n>/issue-field-values \
      --jq '.[] | select(.issue_field_name == "Target date") | .value'
    ```

  - A date written in the PR description can be out of date, so never take it
    from there. If `gh` isn't available, try the issue page with WebFetch. If
    the lookup fails, there's no linked sub-issue, or its Target date is empty,
    ask the user in the wizard. Never give a removal version.
- Note the affected command (e.g. `project proxy`, `extension zip`) and any
  flag, config key, port, or path that changed, along with old and new values.
- As you go, write down every open question. For example:
  - a PR you couldn't read
  - a change whose effect on users isn't clear
  - a change that could go in more than one section
  - a breaking change without clear migration steps
  - a deprecation missing its date or replacement
  - an unknown version

## 2. Classify

The repository uses
[Conventional Commits](https://www.conventionalcommits.org/), so every commit
title has the form `type(scope)!: summary`, for example `feat(extension): …`,
`fix(deps): …` or `fix(proxy)!: …`. The type (`feat`, `fix`, `chore`, `docs`,
`ci`, `test`, `refactor`, …) suggests a section, the scope optionally names the
affected area or command group, and `!` marks a breaking change.

The commit prefix is only a hint. Classify each change by what it does for
users. If you can't tell which section a change belongs in, add it to the open
questions.

| Change | Section |
|---|---|
| Breaking, from any group | `## ⚠️ Breaking changes` (also leave it out of the other sections) |
| Deprecation | `## Deprecated` |
| `feat`, or a new capability even when filed under Maintenance | `## Added` |
| Behaviour change that isn't new and isn't a bug fix | `## Changed` |
| `fix` | `## Fixed` |
| Dependency bumps (`fix(deps)`, `chore(deps)`) | One combined bullet at the end of `## Maintenance`. Name only notable packages and list all PR links |
| CI, tests, internal refactors, docs-only | `## Maintenance`, unless users can see the effect (then classify it as above) |

Leave out any section that has no entries. Keep the section order shown in the
template.

## 3. Resolve open questions with a wizard

Before writing, go through the open questions with the user as a short wizard.
Use AskUserQuestion; if it isn't available, ask in plain text, one numbered
question at a time.

- Ask up to 4 questions per step. Group related questions, for example all
  classification questions together.
- Make each question stand on its own. Name the PR (number and title) and say
  what you found and what's missing.
- Offer the likely answers as options, taken from what you found (e.g. Added /
  Changed / Fixed / Leave out). Don't put a guess in front as the right answer.
  The user can always type their own answer.
- For values only the user knows, such as a removal date, the version, or a
  migration step, ask for the value directly.
- If the user doesn't know or skips a question, leave that detail out of the
  notes. Use a placeholder (`<version>`, `<date>`) only where the template can't
  do without it, and mention it at delivery.

If there are no open questions, skip the wizard.

## 4. Write, following this template

```markdown
# <version>: <short theme of the release, up to 10 words>

<Intro: 3–5 sentences on the most important changes. If there is a breaking change, say so here and point to the section below.>

## ⚠️ Breaking changes

- `<command>` now <new behaviour> instead of <old behaviour>: **<old value>** → **<new value>**. <Why, in one clause.> **<Who has to act> must <exact action, e.g. run `shopware-cli project proxy setup` once (needs sudo)>.** <Who doesn't need to do anything.> <Anything that migrates automatically.> [#1234](https://github.com/shopware/shopware-cli/pull/1234)

## Added

- `<command>` <what users can now do>. [#1234](https://github.com/shopware/shopware-cli/pull/1234)

## Changed

- `<command>` <how the behaviour differs now>. [#1234](https://github.com/shopware/shopware-cli/pull/1234)

## Deprecated

- `<command / flag / config key>` is deprecated. Use `<replacement>` instead. It will be removed after **<YYYY-MM-DD>** (tracked in [#<issue>](https://github.com/shopware/shopware-cli/issues/<issue>)). [#1234](https://github.com/shopware/shopware-cli/pull/1234)

## Fixed

- `<command>` <what now works correctly>. [#1234](https://github.com/shopware/shopware-cli/pull/1234)

## Maintenance

- <What changed for contributors, e.g. CI now runs the deployment tests>. [#1234](https://github.com/shopware/shopware-cli/pull/1234)
- Updated Go dependencies and the JS/PHP verifier dependencies<, including `<notable package>` <version>>. [#1](https://github.com/shopware/shopware-cli/pull/1), [#2](https://github.com/shopware/shopware-cli/pull/2)
```

Style rules:

- Each bullet is one sentence for users, in present tense. Start with the
  command in backticks and describe the effect, not the implementation.
  Maintenance bullets are for contributors: they don't need a command and may
  name the area instead (CI, tests, docs, an internal package).
- Every bullet ends with its PR link(s). Deprecation bullets also link the
  `deprecation` issue when there is one. Don't name authors or commit SHAs.
- Section headings have no emoji, except the warning sign on Breaking changes.
- Leave out parts of the template you have no facts for, such as a "why" clause
  that no source states.

## 5. Deliver

- Give the release notes in one Markdown code block, ready to paste into the
  GitHub release.
- After the code block, list only the details still left open after the wizard
  (placeholders, or details left out because the user skipped a question). If
  nothing is open, say nothing more.

## 6. Optionally update the GitHub release

Updating the release is optional. Offer it once, and never do it without the
user's explicit yes.

- **Offer it only when** nothing is left open (no placeholders, no skipped
  details) and the user has accepted the notes without further changes or
  objections. If they ask for changes, apply them and deliver again before
  offering.
- **If the user gave a release link in step 0:** ask whether to replace that
  release's description with these notes. Name the tag.
- **If the user pasted a list of changes:** say that you can update the release
  description if they give you the release link. If they don't, stop there.
  Take the tag from that link, not the version from step 3. If the two differ,
  ask which release to update before editing.
- **On a yes:** write the notes to a temporary file and run
  `gh release edit <tag> --repo shopware/shopware-cli --notes-file <file>`. Then
  confirm the update with `gh release view <tag> --repo shopware/shopware-cli`
  and give the user the release link. If `gh` isn't available or the edit fails,
  say so and leave the update to the user. Don't try another way.
