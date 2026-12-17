# uah v1.24.0 · release draft

Unreleased. Add user-visible changes as they land. Before publishing, compare the release commit with the last shipped tag, remove anything already shipped and check the defaults. The publishable text starts at **Conversations**. [Runtime measurements](192-runtime-integration/release-checks.md) · [Release procedure](../releasing.md)

## Conversations

- **Ask a side question without steering the main run.** Type `/btw` followed by a question. Keep asking follow-ups in the panel. Esc or Ctrl+C closes it and forgets the exchange. uah keeps up to six exchanges in memory and leaves them out of the main conversation, saved sessions and prompt history. The panel has no tools or forks. Your provider receives the question and a short snapshot of the conversation. Normal usage charges and provider retention rules apply.
- **Prepare a summary while work continues.** Run `UAH_BACKGROUND_COMPACTION=on uah` to try it. At the default settings, preparation can start at 75% of the context window. uah uses the summary only when compaction is due at 90% and the covered history still matches. New messages and tool results stay in order. Preparation is off by default because even a discarded summary can cost tokens.

## Sessions and display

- **Keep more long sessions open.** In a local comparison with v1.23.3, 16 headless workers with 10,002 records each used 414 MiB at idle after two prompts, down from 1,382 MiB. Their combined CPU time fell from 12.21 to 8.71 seconds. Both builds sent identical requests to a scripted server on the same Mac. Short sessions saw smaller gains.
- **Browse long histories with less memory.** uah keeps nearby pages and releases distant ones. Jumping to a distant search result can take an extra read. Streaming answers also reuse unchanged Markdown rows. An indented blank line at the end of a code block no longer crashes the renderer.
- **Resume interrupted commands more safely.** If a shell command may have run before an interruption, recovery reports an unknown outcome instead of running it again. Check the effect before retrying. Completed tool results survive a restart.
- **Unchanged project instructions stay out of follow-ups.** Opening the same workspace through two paths no longer causes included instructions to be sent again just because their display path changed.

## Scripts

- **Run a goal to completion from a script.** `uah exec --goal -o answer.md "Fix the failing tests"` prints and saves the final answer once. A paused, stalled or budget-limited goal exits with status 1 and no success answer. A closed output pipe no longer discards a completed answer file.
- **Pipe text into a prompt or review.** For example, `git diff | uah exec --last - "Summarize this diff"` appends the piped diff to the prompt. A leading `-` reads stdin once. `--stdin` keeps its line-by-line behavior.
- **Choose whether a run can use subagents.** Use `--subagents on` or `--subagents off` with `uah exec`. Existing restrictions still apply. JSON events now include child tool calls, hooks, tool bridge calls and background shell updates.

**Full Changelog** [v1.23.3...v1.24.0](https://github.com/viktordanov/uah/compare/v1.23.3...v1.24.0)
