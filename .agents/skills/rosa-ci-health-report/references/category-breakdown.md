# Additional complete category breakdown

This section is additive. It changes no pass rate, trend, window-completeness
or gating definition, no top-level format rule, no failure-analysis gate, no
handoff artifact field, and no remediation behaviour. It is where informing-only
categories live (the summary holds them out entirely), where every configured
category's per-category `(jobs)` link lives when the summary's overflow rule shed
those links, and — in the oversized-registry last resort only — where any category
line moved out of the summary lives. The summary's size budget is paid for in
informing-only placement and click-through placement first, and in category
coverage only in that last resort, never silently.

## When it is required

**This reply is the full breakdown.** It always lists every configured category
of the pinned registry, including the informing-only categories the summary holds
out. Compose it whenever any informing-only category exists (the summary never
lists those inline, so the thread is where they appear), or the overflow rule shed
any per-category `(jobs)` link from the summary — then it carries every category
**with** its link, so the click-through the inline lines shed stays reachable — or,
in the oversized-registry last resort only, when a category line was moved out of
the summary. Only when none of those hold — no informing-only category exists and
every inline line kept its link — is the inline list the complete view: emit no
reply and no footer pointer, and never compose this reply as a duplicate of a
complete summary.

A run that qualifies for scheduled silence has no report and therefore no
breakdown. Never compose this reply, or its footer pointer, to defeat the
scheduled silence of `no_action_required()`.

The reply lives in the thread as the home for informing-only categories and as
the overflow fallback, so the character budget costs informing-only placement and
per-category click-through placement first, and category coverage only in the
oversized-registry last resort — never silently.

## Rows

Build the rows from the same run and the same reporting window as the summary,
out of the step 2 history and the step 3 figures already computed. Do not issue
a second history query, re-derive a rate by another route, or print a figure
that differs from the summary's.

Emit one row per configured category in the pinned registry, in the same
health-band order the summary's mandatory pre-composition sort produced —
green (:large_green_circle:) first, then yellow (:large_yellow_circle:), then
red (:red_circle:), then white (:white_circle:) last; within a band pass rate
descending, then by name — carrying:

- the category display name from the registry and its step 3 health emoji —
  `:white_circle:` for any category without a computed rate, which covers both
  the `N/A (0/0)` and the `N/A (data unavailable)` forms;
- the pass rate with its `({pass}/{total})` counts, in exactly the forms step 3
  defines and nowhere else: `{rate}% ({pass}/{total})`,
  `{rate}% ({pass}/{total}, incomplete)`, `N/A (0/0)` or
  `N/A (data unavailable)`;
- the trend emoji, or the literal `trend unavailable` when step 3's trend
  availability is not met;
- the category's `(<prow_filter|jobs>)` link when the registry supplies a
  `prow_filter`, omitted when it does not;
- an explicit state marker that keeps the kinds of missing data apart. Every
  marker is judged over the category's **non-informing** jobs only, the same
  population as its rate, so a marker can never contradict the rate beside it.
  The marker describes the row's *coverage*; the rate field, unchanged from
  step 3, reports its *figures*. They are not in one-to-one correspondence:
  different markers can accompany the same rate form, one marker can accompany
  different rate forms, and the marker never changes which form step 3 prints.
  At most one marker per row, first match wins in this order:
  1. `informing only` — the category has no non-informing job at all, so there
     is no rate population to measure;
  2. `unavailable` — no non-informing window is complete **and** no completed
     build was retrieved, so nothing about the category is known;
  3. `partial` — at least one non-informing window is incomplete, and either
     completed builds were retrieved or coverage is mixed (some windows
     complete, some not). A qualified measured rate
     `{rate}% ({pass}/{total}, incomplete)` is a `partial` row, including when
     every window is incomplete: step 3 measures whatever subset came back, and
     the marker says the coverage behind it is partial. Mixed coverage that
     returned no completed build is a `partial` row too, and it prints the same
     `N/A (data unavailable)` rate form as an `unavailable` row — step 3 gives
     that form to every incomplete current window whose retrieved subset is
     empty, whether or not some window of the population was complete. Keep the
     rate exactly as step 3 computes it: the marker never downgrades a measured
     rate to an `N/A` form, and never upgrades an `N/A` form to a measured one;
  4. `no runs` — every non-informing window is complete and none held a
     completed build;
  5. no marker at all — every non-informing window is complete and a rate is
     measured.

  A quiet job whose source was exhausted has a complete window (step 3), so a
  quiet category is `no runs`, never `unavailable`. Never show an incomplete
  window as `no runs`, and never omit the marker from a row whose rate carries
  the `, incomplete` qualifier;
- the count-only informing tally `informing {passing}/{total}` when the
  category has informing jobs with data, omitted when it has none. Informing
  jobs stay out of the row's rate, its counts and its trend exactly as step 3
  requires; the tally is a separate figure beside them and is never folded into
  the rate.

Row format:

```
{emoji} *{Category}:* {rate}% ({pass}/{total}) {trend} [-- no runs | -- partial | -- unavailable | -- informing only] [· informing {p}/{t}] (<prow_filter|jobs>)
```

An `N/A (0/0)` or `N/A (data unavailable)` form, and the `, incomplete`
qualifier, replace the whole `{rate}% ({pass}/{total})` span exactly as they do
in the summary — never only the percentage.

An `informing only` category has an empty rate population, so step 3 resolves
its rate to `N/A (0/0)` and its trend to `trend unavailable`. The marker is what
tells a reader that those values mean "nothing to measure here" rather than "a
category that ran nothing": its informing tally beside them may well show
builds.

## Coverage and reconciliation check

Before composing the reply, check it against the pinned registry and the
figures already computed:

1. every configured category `id` appears exactly once — no missing category,
   no duplicate row. Match on `id`, which the registry pairs with the display
   name the row prints;
2. the row count equals the number of categories in the pinned registry, and
   the row set matches the categories written to the step 6 artifact;
3. the rows' non-informing `{pass}` and `{total}` sum to the combined
   `*Gating:*` and `*Non-gating:*` counts, which is the overall rate's
   population;
4. the rows' informing tallies sum to the `*Informing:*` rollup;
5. a category that also has a summary line shows the same rate, counts, trend
   and emoji in both places.

These checks reconcile the existing step 3 definitions; they introduce no new
calculation. A category excluded from the rates — nothing retrieved, no
completed build, or informing jobs only — contributes zero to check 3 and states
why in its row marker; its informing jobs still contribute to check 4. A rollup
printed in an `N/A` form carries no counts and so contributes nothing to check
3: reconcile against whichever rollup does carry counts, and skip check 3
entirely when neither does. If a check fails, do not drop, merge or invent a row
to make it pass: deliver the rows as computed, prepend
`:warning: coverage check failed: {what did not reconcile}` above the reply's
opening sentence, and leave the summary and every figure unchanged.

## Delivery

Compose this reply after any failure-analysis, registry-drift and remediation
replies and before the phase-breakdown reply, in the same single
`set_response_element` call, under step 4's single threading rule:
`---THREAD_DETAILS---` if it is the first reply of the response, otherwise
`---THREAD_BREAK---`. Never create another top-level message or a second
thread.

Begin the reply with: `Complete category breakdown for the same reporting
window; one row per configured category.` — below the
`:warning: coverage check failed:` line when the coverage check prepended one.

If the rows do not fit a single reply, continue them across further replies in
the same thread, each separated by `---THREAD_BREAK---` and each labelled
`Complete category breakdown ({n} of {replies})`, splitting only between whole
rows. The opening sentence above goes on the first reply only; the continuations
carry their label and their rows. The existing in-thread attachment mechanism
(the phase follow-up's self-contained HTML file is the supported example) may
carry the same rows in addition, never instead of the labelled replies, and
never as a reason to leave a row out. If attachment delivery is unavailable, the
labelled replies are the delivery and nothing is lost.
