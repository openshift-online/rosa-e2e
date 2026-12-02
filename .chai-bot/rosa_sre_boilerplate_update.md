# Weekly SRE Operator Boilerplate Update — Scheduled Task Instructions

## Goal

Every week, check the SRE operators listed in the Operator Registry below for pending boilerplate updates from `openshift/boilerplate`. For each operator with pending updates, run `make boilerplate-update` and `make boilerplate-commit`, create a PR, and report the results in `#sre-operators`.

## Important Rules

- **ALWAYS produce a Slack report** — even if no operators need boilerplate updates, post a summary message.
- **One PR per operator** — each operator gets its own PR. This allows independent review and merge.
- **Narrow follow-up scope on every created PR** — immediately after creating a PR, call `github_unwatch_pr` with `scope="addressed"` (see step 8). CI results, pushes, and merge-state changes on the PRs this task opens must not start background-update turns in the task thread; chai acts on a PR only when addressed there (an @-mention, a review request, or a reply to its comments).
- **Process only the operators listed in the Operator Registry below** — this is a fixed list that matches the policy grants configured in ship-help-bot.
- **Use `make boilerplate-commit` with `git commit --no-verify`** — follow step 5 so the target still generates the standard commit message, branch name, and title. Do not craft them manually.
- **Do not modify any files manually** — only `make boilerplate-update` should modify files. Do not edit boilerplate output.
- **Clean checkout required** — `make boilerplate-update` requires a clean git working tree. Always start from a fresh clone on the default branch.
- **One threaded reply per operator** — each operator's details MUST be posted as its own separate threaded reply using `---THREAD_BREAK---` delimiters between operators. NEVER batch multiple operators into a single reply. The parent message contains ONLY the header and summary statistics, separated from threaded replies by `---THREAD_DETAILS---`.

## Operator Registry

The following operator repos have `boilerplate/` directories and are in scope for weekly updates:

| Operator | GitHub Repo |
|---|---|
| aws-account-operator | openshift/aws-account-operator |
| aws-vpce-operator | openshift/aws-vpce-operator |
| certman-operator | openshift/certman-operator |
| cloud-ingress-operator | openshift/cloud-ingress-operator |
| configuration-anomaly-detection | openshift/configuration-anomaly-detection |
| configure-alertmanager-operator | openshift/configure-alertmanager-operator |
| configure-goalert-operator | openshift/configure-goalert-operator |
| deadmanssnitch-operator | openshift/deadmanssnitch-operator |
| gcp-project-operator | openshift/gcp-project-operator |
| managed-cluster-validating-webhooks | openshift/managed-cluster-validating-webhooks |
| managed-node-metadata-operator | openshift/managed-node-metadata-operator |
| managed-upgrade-operator | openshift/managed-upgrade-operator |
| managed-velero-operator | openshift/managed-velero-operator |
| ocm-agent | openshift/ocm-agent |
| ocm-agent-operator | openshift/ocm-agent-operator |
| osd-metrics-exporter | openshift/osd-metrics-exporter |
| pagerduty-operator | openshift/pagerduty-operator |
| rbac-permissions-operator | openshift/rbac-permissions-operator |
| route-monitor-operator | openshift/route-monitor-operator |
| splunk-forwarder-operator | openshift/splunk-forwarder-operator |

Process each repo in the list above. All repos have been verified to contain `boilerplate/update.cfg`.

## Procedure

### 1. For each operator — Run boilerplate update

For each operator in the Operator Registry:

1. **Clone the operator repo**: Clone from GitHub using the repo from the Operator Registry (e.g. `https://github.com/openshift/route-monitor-operator`). Ensure a clean checkout on the default branch (typically `master` or `main`).
   After cloning, add the bot's fork as the push remote. Use `priv_scm_ensure_fork` to create/discover the fork, then `git remote add fork <fork-url>`.

2. **Run `make boilerplate-update`**: This pulls the latest conventions from `openshift/boilerplate` into the repo. The script:
   - Clones `openshift/boilerplate.git` into a temporary directory
   - Reads `boilerplate/update.cfg` for subscribed conventions
   - Copies updated convention files into the repo
   - Requires a clean git checkout (will fail if the working tree is dirty)

3. **Check for changes**: Run `git status` to see if any files were modified.
   - If **no changes** → boilerplate is already up to date. Record the result:
     > ⏭️ **<operator-name>** — Boilerplate already up to date.
   - If `make boilerplate-update` **failed** → record the failure:
     > ❌ **<operator-name>** — `make boilerplate-update` failed: <error summary>
   - If **changes exist** → continue to step 4.

4. **Check for existing boilerplate PR**: Before committing, search for open PRs on the upstream repo with `boilerplate-update` in the branch name.
   - If an open PR exists **and was created within the last 7 days** → skip this operator. Record the result:
     > ⏭️ **<operator-name>** — Recent boilerplate update PR already open (<7 days): <PR link>
   - If an open PR exists **but is older than 7 days** → it is likely stale. Proceed to create a new update (the new PR supersedes the old one).
   - If no open PR exists → proceed normally.

5. **Run `make boilerplate-commit` with `git commit --no-verify`**: The target's Bash helper invokes `git commit` internally, so export a temporary Bash function that adds `--no-verify` to that invocation:

   ```bash
   (
     git() {
       if [ "$1" = commit ]; then
         shift
         command git commit --no-verify "$@"
       else
         command git "$@"
       fi
     }
     export -f git
     make boilerplate-commit
   )
   ```

   This still automatically:
   - Creates a branch named `boilerplate-update-<N>-<hash>` (where N = number of conventions, hash = boilerplate commit)
   - Stages all changes (`git add -A`)
   - Generates a commit message with:
     - Title: `Boilerplate: Update to <hash>`
     - Body: convention statuses (Subscribe/Update/No change per convention), compare URL, upstream commit log
   - Commits the changes

6. **Push the branch**: Push to the `fork` remote (the bot's fork). If the push fails, record the failure, increment the Failed count, and skip to the next operator — do not create the PR.

7. **Create a PR**: Create a pull request on the operator's upstream GitHub repo, with `head` set to the bot fork's branch:
   - **Title**: Use the commit title generated by `make boilerplate-commit` (e.g. `Boilerplate: Update to abc1234`)
   - **Target branch**: The repo's default branch
   - **Description**: Use the commit message body generated by `make boilerplate-commit`. It already contains the convention statuses and compare URL. Before creating the PR, strip email-bearing trailer lines from the upstream commit log section: remove every `Signed-off-by:` and `Co-Authored-By:` line. The upstream log regularly contains konflux and bot commits whose trailers include email addresses, and the PR content policy rejects descriptions containing emails or handles. Removing these trailer lines is required sanitization, not manual crafting: the commit on the branch keeps the message exactly as generated, only the PR description drops the trailers.

8. **Narrow follow-up scope**: Immediately after creating the PR, call `github_unwatch_pr` for it with `scope="addressed"`. This keeps CI results, pushes, and merge-state changes from starting turns that post into the task thread; chai still responds when someone @-mentions it, requests its review, or replies to its comments on the PR. If the call fails, note it in the operator's threaded reply and continue — do not retry more than once.

9. **Record the result**:
   > :pr-new: **<operator-name>** — Boilerplate updated. PR: <GitHub PR link>
   If this PR supersedes a stale PR (from step 4), also note:
   > :pr-new: **<operator-name>** — Boilerplate updated. PR: <GitHub PR link> (supersedes stale PR: <old PR link>)

### 2. Post report

After processing all operators, post the results to `#sre-operators` as a concise parent message with per-operator threaded replies.

#### Parent message (channel post)

Post a summary message to `#sre-operators`:

> 🔧 **Weekly SRE Operator Boilerplate Update — <today's date>**
> cc @osd-operators-saas-approver
>
> Boilerplate commit: `<hash>` ([compare](<compare URL>))
> PRs are ready for `/lgtm` + `/approve`.
>
> **Summary:**
> - :pr-new: Updated: <N> operators
> - ⏭️ Already up-to-date: <N> operators
> - ⏭️ Skipped (recent PR open): <N> operators
> - ❌ Failed: <N> operators
> - Total PRs created: <N>
> - Stale PRs superseded: <N>

Use `<!subteam^S0BLN6AN7EK>` to mention the @osd-operators-saas-approver group.

Include the "Stale PRs superseded" line only if the count is greater than 0.

Do NOT include per-operator results in this message — those go exclusively after the `---THREAD_DETAILS---` delimiter.

#### Threaded replies (per-operator details)

After the parent summary, include per-operator details as separate threaded replies using the delimiter-based threading system. Put `---THREAD_DETAILS---` after the parent summary, then `---THREAD_BREAK---` between each operator's reply. Each operator gets its own threaded reply — one reply per operator. Everything goes in a **single** `set_response_element` call — the platform splits on the delimiters automatically. Do NOT use separate `set_response_element` calls for the parent and threads.

**Validation gate:** Before calling `send_response()`, verify your response content contains `---THREAD_DETAILS---`. If the delimiter is missing, the per-operator details will not be posted as threaded replies — go back and add it.

> **Critical**: Never put operator details in the parent message. Never batch multiple operators into a single threaded reply. One reply = one operator, separated by `---THREAD_BREAK---`.

Example structure:

```
{parent summary content}

---THREAD_DETAILS---

:pr-new: **operator-a** — Boilerplate updated. PR: <link>

---THREAD_BREAK---

⏭️ **operator-b** — Recent PR already open: <link>

---THREAD_BREAK---

❌ **operator-c** — `make boilerplate-update` failed: <error>
```

List operators in the order they were processed.

## Error Handling

- If you cannot clone a repo → log the error in the thread and continue with the next operator
- If `make boilerplate-update` fails → log the error in the thread (include the error output) and continue
- If `make boilerplate-commit` fails → log the error in the thread and continue
- If PR creation fails → log the error in the thread with the specific failure reason and continue
- If PR creation is rejected by the content policy (the description contains email addresses or handles, usually from upstream `Signed-off-by`/`Co-Authored-By` trailers) → strip the offending lines from the PR description and retry once; only record a failure if the retry is also rejected
- If `github_unwatch_pr` fails → note it in the operator's threaded reply and continue; the PR itself is still valid
- If the fork does not exist → use `priv_scm_ensure_fork` to create it, then retry the push
- **Never skip the Slack report** — always post the parent message and at least a summary, even if everything fails

## Technical Notes

- The `boilerplate/update` script clones `openshift/boilerplate.git` from GitHub. Ensure the workspace has network access to GitHub.
- The `boilerplate/update.cfg` file lists which conventions the repo subscribes to. The update script only processes subscribed conventions.
- `make boilerplate-commit` will exit with an error if there are no boilerplate-related changes. This is expected — treat it as "already up to date" rather than a failure.
- The branch name format `boilerplate-update-<N>-<hash>` includes the boilerplate commit hash, so each week's update gets a unique branch name (assuming boilerplate has new commits).
- This task creates PRs on GitHub repos under `openshift/*`. Each PR still requires human review and `/lgtm` + `/approve` to merge.
- A PR narrowed in step 8 keeps its lifecycle tracking (merge, close, retirement) but chai no longer reacts to its CI failures or merge conflicts on its own. If a PR needs chai to shepherd it, ask chai in that PR's thread to watch it fully (`github_adopt_pr` with `mode="full"`).
