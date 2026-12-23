# Step 4: Channel response (top-level summary)

Post a concise summary as your channel response. This is the top-level message
that everyone sees. **Brevity is critical** -- this message posts daily to a
busy channel.

**Do NOT include:**
- The `[Scheduled task: ...]` metadata line
- A `Source:` line referencing ci-status-jobs.yaml
- A "Key issues needing attention" section
- Per-job breakdowns or job names (those go in threaded replies)
- Per-job detail for categories with no Prow run data — a non-informing no-data
  category's summary line carries only the `:white_circle: no runs` (or
  `:white_circle: … N/A (data unavailable)`) form, and informing-only categories
  have no summary line at all: they move to the thread (see the category-list
  rules below). The complete category breakdown reply carries every category and
  adds the state markers `no runs`, `unavailable`, `partial` or `informing only`
  per that section

**If all categories >= 80%**: skip failure analysis, not reconciliation.
Proceed to step 6 (write handoff artifact), then step 7 (shared drift/failure
remediation). If an actionable drift change or materially incomplete check
merits delivery, use the same per-category format below with only the relevant
drift, complete-category-breakdown and phase replies; otherwise retain
scheduled silence with `no_action_required()` after required checks and
artifact writing. Do not manufacture a no-drift message.

**Format** (used for both all-green and mixed reports):

```
*ROSA CI Daily Health -- {DATE} -- {overall_rate}%*
*Gating:* {gating_rate}% ({gating_pass}/{gating_total}) -- {gating_trend}
*Non-gating:* {non_gating_rate}% ({non_gating_pass}/{non_gating_total}) -- {non_gating_trend}
*Informing:* {informing_pass}/{informing_total} passing (excluded from pass rates)

{emoji} *{Category}:* {rate}% ({pass}/{total}) {trend} (<prow_filter|jobs>)
{emoji} *{Category}:* {rate}% ({pass}/{total}) {trend} -- {brief inline note} (<prow_filter|jobs>)
...

_{N} categories skipped (no runs) · full breakdown in thread ({total} categories) · <https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage|Sippy> · <https://prow.ci.openshift.org/?type=periodic&job=*rosa*|Prow> · <https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health|Dashboard>_
```

Every footer clause other than the three links is conditional — the ones before
them and the `Registry drift:` clause after them alike: emit each when its rule
below says to, drop it otherwise. The three links are always present.

**Sort before composing.** Before writing any category line, sort the
category list by health color band: green (:large_green_circle:) first, then
yellow (:large_yellow_circle:), then red (:red_circle:), then white
(:white_circle:) last; within a band by pass rate descending, then by name.
Compose the lines from the sorted list — never emit them in registry order or
in the order they were fetched. This sort is a mandatory, mechanical
pre-composition step, not a styling preference: the delivered list must not
match the registry's category order unless the registry order already
coincides with the band order.

**Rules:**
- **Mandatory headline block — never omit.** Every delivered report opens with
  exactly these three lines, in this order and adjacent: the
  `*ROSA CI Daily Health -- {DATE} -- {overall_rate}%*` header, then
  `*Gating:*`, then `*Non-gating:*`. Emit all three on every delivered report —
  all-green, mixed, drift-only, zero-denominator and trend-unavailable runs
  alike. Their presence never depends on trend availability, on how many
  categories have data, or on how healthy the run is. When a field cannot be
  filled, degrade the **field** (`N/A (0/0)`, `N/A (data unavailable)`,
  `trend unavailable`) — never the line. The only alternative to this block is
  scheduled silence, not a shorter report. Exactly one optional `:warning:`
  line may precede the header — the Prow/GCS no-data warning (Constraints) and
  the step 6 artifact-failure warning share that single line when both apply.
  Nothing else may appear above the header.
- `{overall_rate}` is the weighted pass rate across all jobs with data (total
  passes / total builds, rounded to nearest integer). Its `N/A (0/0)` and
  `N/A (data unavailable)` forms replace the whole `{overall_rate}%` token
  including the percent sign — never render `N/A (0/0)%`.
- The two-line gating rollup goes directly under the header, before the
  per-category list. `{gating_rate}` is the weighted pass rate across gating
  jobs with data; `{non_gating_rate}` across non-gating jobs with data (see
  "Gating vs non-gating pass rate" in step 3). Each line keeps its rate and its
  `({pass}/{total})` counts, qualified `, incomplete` when its current window
  is; an `N/A` form replaces that whole span, percent sign included, rather
  than only the percentage.
- `{gating_trend}` / `{non_gating_trend}` use the same 7-day trend emoji as
  categories, or the literal `trend unavailable` when either of that
  population's windows is incomplete (see "Trend availability" in step 3). The
  same applies to the per-category `{trend}` field.
- **Partial coverage.** If any registry job's current window is incomplete in
  step 2 — fetch error, denial, truncation, or a cap with no proof of
  exhaustion — the printed rates cover only the retrieved subset: append a
  short `partial data ({N} jobs unavailable)` clause to the footer line,
  separated by ` · `, where N counts the jobs whose current window is
  incomplete. This is distinct from the no-run category count, and distinct
  from the more-than-half-missing warning in Constraints. Canonical footer
  clause order: skipped-category count · partial data · complete-breakdown
  pointer · Sippy · Prow · Dashboard · `Registry drift:`.
- **Complete-breakdown pointer.** The summary carries one line per configured
  category except informing-only ones (see the category-list rules below); the
  overflow rule sheds per-category links, not lines. Append `full breakdown in
  thread ({total} categories)` to the footer in its canonical position — where
  `{total}` is the number of categories in the pinned registry — and compose the
  complete category breakdown reply (see
  [category-breakdown.md](category-breakdown.md)) whenever any informing-only
  category was held out of the inline list, the overflow rule shed any
  per-category `(jobs)` link, or the oversized-registry last resort moved a line
  to the thread: the breakdown reply lists every category in the same
  health-band order as the summary **with** its link, so the held-out
  informing-only categories and any shed
  click-through stay reachable. Omit the clause and the reply only when the inline
  list already is the complete view — no informing-only category exists and every
  inline line kept its link.
- `*Informing:*` is a count-only rollup for `informing: true` jobs with data
  ({passing}/{total}, no percentage, no trend — they are excluded from every
  rate). Omit the line entirely when no informing jobs have data.
- List categories in the order the mandatory pre-composition sort produced:
  green (:large_green_circle:) first, then yellow (:large_yellow_circle:),
  then red (:red_circle:), then white (:white_circle:, no run data) last — the
  same order as the health-indicator legend. Within a band, pass rate
  descending, then by name. **One category per line.** Never combine multiple categories on the
  same line with `·` separators. Every category except informing-only ones (see
  the dedicated rule below) gets its own line with its own emoji, pass rate, trend
  field, and (jobs) link — green categories included, and non-informing no-data
  categories included as visible
  `:white_circle: *{Category}:* no runs (<prow_filter|jobs>)` lines at the end
  of the list rather than a footer count alone — subject only to the overflow
  rule in the pre-delivery checklist. A category earns a `no runs` line only
  when its non-informing current window is **complete** and held no completed
  build; a category whose current window is incomplete is not "no runs" (its
  unknown data counts toward the footer's partial-data clause, and its line
  carries the `N/A (data unavailable)` rate form instead).
- **Informing-only categories are not listed inline.** A category whose jobs are
  all `informing: true` — so it has no rate population and step 3 resolves it to
  `N/A (0/0)` with the `informing only` marker — is left out of the first
  message's category list entirely and appears only in the complete category
  breakdown thread reply. These pre-GA project categories are already represented
  in the headline `*Informing:*` rollup, so keeping their per-category lines out
  of the channel message removes noise without losing them; their presence
  triggers the complete-breakdown pointer and reply (above) even when no
  per-category link was shed. This holds for informing-**only** categories: a
  category with any non-informing job keeps its normal green/yellow/red line
  inline, and a non-informing `no runs` white line stays inline as above.
- For yellow/red categories, add a **short** inline note after the trend field
  (e.g., `-- AMD64 & E2E at 40%`, `-- stale since Jun 17`, `-- 1 run in 30d`).
  Keep notes under 40 characters.
- If any categories had zero Prow run data over a complete window, mention the
  count in the footer line (e.g., `2 categories skipped (no runs)`), in
  addition to their `:white_circle:` lines in the list. A category whose
  current window is merely incomplete is not "no runs": it counts toward
  partial data instead. Omit this part if all categories have data.
- Combine Sippy, Prow, and Dashboard links on the footer line separated by
  ` · `. Only when step 1b warrants attention, append one concise
  `Registry drift: {result / PR link / material gap}` clause to that same
  footer; details belong in the threaded drift reply. Stay within the summary
  limit and do not add a drift section below category lines.
- Append a small `(<prow_filter_url|jobs>)` link at the end of each category
  line using the `prow_filter` URL from ci-status-jobs.yaml, so readers can click
  through to the Prow job-history for that category. These links are the summary's
  largest adjustable cost (~125 characters each); the overflow rule below sheds
  them — green/yellow/white first, red last — to keep every category line in the
  first message when the draft exceeds the budget.
- Do NOT repeat category details in a separate section below the list.

**Pre-delivery structural checklist (summary):** run this immediately before
composing the response element, and then verify the composed draft against it
with the self-verification pass below. It applies only to a *delivered* report;
a run that qualifies for scheduled silence (step 7 / Constraints) skips it,
because silence is not a report.

1. Line 1 is the `*ROSA CI Daily Health -- {DATE} -- ...*` header, carrying the
   date and the overall current-period rate (or its `N/A` form), optionally
   preceded by the single `:warning:` line.
2. Line 2 is `*Gating:*` and line 3 is `*Non-gating:*`, in that order, directly
   under the header, with no other line between them.
3. Each of those two lines carries a rate with its `({pass}/{total})` counts —
   qualified `, incomplete` for an incomplete current window — or `N/A (0/0)` /
   `N/A (data unavailable)`, plus either a trend emoji or the literal
   `trend unavailable`.
4. `*Informing:*` is present immediately after `*Non-gating:*` if and only if
   at least one informing job has data; it is count-only, with no percentage
   and no trend field.
5. No percentage anywhere includes informing jobs, and every trend excludes
   them from both comparison windows.
6. No `0%` stands in for a zero denominator, no `0/0` stands in for an
   incomplete window, and no trend emoji is printed unless both windows are
   complete.
7. Every category except informing-only ones — with data or with none — has its
   own line with its own emoji, rate (or `no runs`), trend field on lines with
   data (no-run lines omit it, per the `:white_circle: … no runs` form) and
   `(jobs)` link (unless the overflow rule shed it), ordered green, yellow, red,
   white; informing-only categories appear only in the thread breakdown reply, not
   inline. The footer is the last line.
8. The summary is within the 2900-character budget in Constraints, or the
   overflow rule below has shed per-category links (green/yellow/white first,
   red last) to bring it within budget while every category line remains. Only
   the oversized-registry last resort may move a line to the thread.
9. The inline list carries exactly one line per configured category of the
   pinned registry except informing-only ones. When any informing-only category
   was held out, the overflow rule shed any per-category link, or the last-resort
   fallback moved a line, the footer carries the complete-breakdown pointer and
   the complete category breakdown reply is composed, so every category and every
   per-category link stays reachable.

Never satisfy a failing item by deleting a required line. **Overflow rule — shed
links, keep every category inline.** Category lines live in the first message,
and every configured category except informing-only ones keeps its own line
there: overflow never moves a category to the thread (informing-only categories
are held out by the category-list rules above, not by the overflow rule). The
summary targets **2900 characters** — a safe margin
under Slack's ~3000-character single-message ceiling, past which a reply is
truncated. Compose every category line with its `(<prow_filter|jobs>)` link,
then, if the draft exceeds 2900 characters, reclaim space by dropping the
per-category links — never the lines — re-measuring after each step and stopping
as soon as the draft fits:

1. first shorten any inline notes to their 40-character cap;
2. drop the links from **green, yellow and white** lines together, keeping the
   links on **red** lines — red is where click-through to investigate matters
   most, so its links are shed last;
3. if it is still over, drop the links from **red** lines too, so no category
   line carries a link.

Whenever any per-category link is dropped, append `full breakdown in thread
({total} categories)` to the footer in its canonical position and compose the
complete category breakdown reply (see
[category-breakdown.md](category-breakdown.md)): it lists every category in the
same health-band order as the summary **with** its `(jobs)` link, so the
click-through the inline lines
shed is still one tap away. When no link is dropped **and** no informing-only
category was held out — the draft fit with every link and every configured
category is a line — the inline list is the complete view: emit no breakdown
reply and no footer pointer. If any informing-only category was held out, the
breakdown reply and the footer pointer are still required even though no link was
shed, so those held-out categories stay reachable (see the informing-only rule
and the complete-breakdown pointer above).

The 2900-character figure is a target with margin, not the hard limit. Once every
per-category link has been shed, deliver the draft as it stands when it is within
the ~3000-character hard ceiling — including when it lands in the 2900–3000 band;
there is nothing left to shed and no line may move for a draft under the ceiling.
Only a draft still over ~3000 characters with all links already gone reaches the
last-resort fallback below.

**Last-resort fallback (oversized registry only).** If the draft still exceeds
the ~3000-character hard ceiling after every per-category link is gone — only
possible once the registry has grown far past today's 22 categories, whose bare
lines total ~2200 characters — fall back to moving the healthiest bands into the
complete category breakdown reply to stay under the ceiling: remove **green**
lines first, then **white**, by band, never a yellow or red line while a
healthier one remains, keeping the retained lines in color-band order and the
footer's complete-breakdown pointer present. This is the only case in which a
category leaves the first message. If the ceiling is still exceeded with only
yellow, red and the mandatory blocks remaining, shorten the footer by dropping
its optional clauses in this order — the `Registry drift:` clause first (compose
the threaded drift reply if it is not already present, so the drift result is
still delivered), then the skipped-category count — and deliver over the ceiling
rather than dropping a yellow or red line or a required line. The three links
(Sippy, Prow, Dashboard), and — whenever any category was moved to the thread —
the complete-breakdown pointer, are required footer content: never drop them, only
the optional clauses named above may go. Without the pointer the thread that holds
the moved categories is unreachable.

The headline block is never dropped, shortened, merged onto one line, or traded
against the character budget. Dropping a category *line* in the last-resort
fallback never drops that category's step 5 analysis — the threading gate
follows the computed health, not the emitted lines. Shedding a per-category link,
or moving a line in the last resort, never silently loses anything: the breakdown
reply carries it. That is a placement cost — click-through first, and coverage
only in the oversized-registry last resort — not a loss of any figure or
category.

**Self-verification pass (mandatory, before the step 6 artifact and
`send_response()`):** the checklist above is not advisory. After composing the
draft summary, verify every checklist item against the draft as delivered text
— not as intent:

1. Count the lines: the headline block is exactly three adjacent lines in order
   (header, `*Gating:*`, `*Non-gating:*`), each category is one line, and the
   footer is last.
2. Check each category line's emoji against its computed band, and the list
   order against the color bands: green → yellow → red → white, within a band
   pass rate descending then name. The delivered order must NOT equal the
   registry's category order unless the two coincide by chance —
   registry-order output is the single most common violation of this rule. Every
   configured category except informing-only ones appears inline — short of the
   oversized-registry last-resort fallback (item 3), which may move a
   healthiest-band line to the breakdown and is not a violation; the overflow rule
   otherwise sheds links, not lines. Non-informing no-data categories appear as
   `:white_circle: … no runs` lines, not only a footer count. Informing-only
   categories appear only in the breakdown reply, never inline.
3. Check the overflow result: every configured category except informing-only
   ones has its own line inline. If any informing-only category was held out, or
   any per-category link was shed, the footer's complete-breakdown pointer is
   present and the breakdown reply carries every category with its link (red links
   are the last shed). Only in the last-resort fallback may a non-informing line
   be absent inline — and then no yellow or red line is absent while a green or
   white line remains, and every moved category appears in the breakdown reply.
4. Check mechanics: real emoji rendered (no `:white_check_mark:`-style
   shortcodes left as literal text), footer clauses in canonical order, no `0%`
   for a zero denominator, `N/A` forms intact, informing jobs excluded from
   rates and trends, total length within the Constraints limit or within the
   over-limit fallback the overflow rule permits (only yellow, red and mandatory
   lines remaining).
5. Any violation: fix the draft and re-verify from item 1. At most two
   fix-and-re-verify passes — the loop is bounded, never open-ended.
6. If a violation remains after the second pass, do not block delivery: deliver
   the best draft unchanged and record every remaining violation in the handoff
   artifact's `format_violations` field so the drift is visible and fixable,
   never silent. A clean pass records `format_violations: []`.

This pass changes no rates, gates, or threading rules — it only checks that the
delivered text matches the format this document specifies.

**Scenario examples** (illustrative values only, from a smaller registry than
the live one). Except where a footer is shown, these are headline fragments:
the category lines and the footer are omitted for brevity, and a delivered
report always ends with the footer. A footer-bearing example may still elide
category lines with a `...` line; an example showing no category line at all is
showing an overflowed summary.

*Trends available, informing jobs with data:*

```
*ROSA CI Daily Health -- 2026-07-25 -- 85%*
*Gating:* 94% (47/50) -- :left_right_arrow:
*Non-gating:* 71% (22/31) -- :chart_with_downwards_trend:
*Informing:* 3/9 passing (excluded from pass rates)
```

*Comparison history capped, truncated or missing:*

```
*ROSA CI Daily Health -- 2026-07-25 -- 85%*
*Gating:* 94% (47/50) -- trend unavailable
*Non-gating:* 71% (22/31) -- trend unavailable
```

Here the current window is complete for every job and only the previous window
was capped, so the rates and counts stand and only the trend field degrades.
The overall rate is the two rollups combined: (47+22)/(50+31) = 69/81 = 85%.

*No informing job has data:* omit only the `*Informing:*` line. The header and
both rollup lines are still emitted.

*Zero denominator in one population:*

```
*ROSA CI Daily Health -- 2026-07-25 -- 71%*
*Gating:* N/A (0/0) -- trend unavailable
*Non-gating:* 71% (22/31) -- :left_right_arrow:
```

The gating population's current window is complete and genuinely held no
completed build, so `N/A (0/0)` is honest and `0%` would not be; its trend is
unavailable by definition. The overall rate is the non-gating population alone:
22/31 = 71%.

*Partial current-period data (incomplete current history for some jobs):*

```
*ROSA CI Daily Health -- 2026-07-25 -- 85%*
*Gating:* 94% (47/50) -- :left_right_arrow:
*Non-gating:* 71% (22/31, incomplete) -- trend unavailable

:large_green_circle: *ROSA HCP E2E:* 92% (23/25) :left_right_arrow: (<prow_filter|jobs>)
...

_1 category skipped (no runs) · partial data (4 jobs unavailable) · full breakdown in thread (19 categories) · <https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage|Sippy> · <https://prow.ci.openshift.org/?type=periodic&job=*rosa*|Prow> · <https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health|Dashboard>_
```

An incomplete current window reduces coverage, not the pass rate: the
unretrieved jobs are excluded from the denominators and never counted as
failures. Availability is decided per line: here the four unretrieved jobs are
all non-gating and none belongs to the listed category, so the gating rollup
and that category keep complete windows, while the non-gating rollup is
qualified `, incomplete` and loses its trend. The header carries no counts, so
the footer's partial-data clause is what qualifies the 85%. The remaining
category lines are elided here as `...`. The skipped category is not among
them, so the footer also points at the complete category breakdown reply, where
every configured category appears one row each.

*Current history unavailable for the whole population:*

```
*ROSA CI Daily Health -- 2026-07-25 -- N/A (data unavailable)*
*Gating:* N/A (data unavailable) -- trend unavailable
*Non-gating:* N/A (data unavailable) -- trend unavailable
```

Nothing was retrieved, so nothing is known. `N/A (data unavailable)` says
exactly that, where `N/A (0/0)` would falsely assert that every job ran
nothing. Reserve `N/A (0/0)` for a current window that is complete for the
whole population and genuinely held no completed build.

*Summary over the character budget (overflow — links shed, every category stays
inline):*

```
*ROSA CI Daily Health -- 2026-07-25 -- 85%*
*Gating:* 94% (47/50) -- :left_right_arrow:
*Non-gating:* 71% (22/31) -- :chart_with_downwards_trend:
:large_green_circle: *ROSA HCP E2E:* 92% (23/25) :left_right_arrow:
:large_yellow_circle: *FVT HCP Integration:* 60% (6/10) :left_right_arrow: -- 2 jobs no runs
:red_circle: *ROSA CX E2E:* 33% (2/6) :chart_with_downwards_trend: -- KMS + Shared VPC down (<prow_filter|jobs>)
:white_circle: *OSD GCP E2E:* no runs

_2 categories skipped (no runs) · full breakdown in thread (19 categories) · <https://sippy.dptools.openshift.org/sippy-ng/release/rosa-stage|Sippy> · <https://prow.ci.openshift.org/?type=periodic&job=*rosa*|Prow> · <https://rosa-eng-dashboard.apps.engineering.openshift.org/executive#ci-health|Dashboard>_
```

The notes were already at their 40-character cap and the list still did not fit,
so the per-category links were shed from the green, yellow and white lines while
the red line kept its link — red is where click-through matters most. Every
configured category keeps its own line in the first message, in color-band order;
the headline block, the footer and every rate stand unchanged. Because links were
shed, the footer carries the complete-breakdown pointer and the complete category
breakdown reply lists every category in the same health-band order as the
summary **with** its `(jobs)`
link, so no click-through is lost.

*All categories green and the report is delivered:* the same three-line
headline block is emitted, followed by the green category lines and the footer
— or, when those lines do not fit, by the footer alone carrying its
complete-breakdown pointer. Healthy is a reason to skip failure analysis, not a
reason to skip the headline block.

**Threading gate:** Before proceeding, check: did this run **compute** any
:red_circle: or :large_yellow_circle: category, whether or not its line
survived the overflow rule? If yes, step 5 is **mandatory** — do not call
`send_response()` until threaded replies are composed. If every computed
category is :large_green_circle:, or no category had data at all, skip step 5
and proceed directly to step 6 (write handoff artifact). The complete category
breakdown reply is not failure analysis: it never satisfies this gate, never
substitutes for a step 5 reply, and is never a reason to enter step 5.

**Single threading rule:** The first reply uses `---THREAD_DETAILS---`; every
subsequent reply uses `---THREAD_BREAK---`, regardless of reply type (failure
analysis, registry drift, remediation, complete category breakdown or phase
breakdown). Never emit a second `---THREAD_DETAILS---` in one response. Apply
this rule on delivered all-green reports too.
