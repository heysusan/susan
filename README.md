# Susan

**Warning:** Susan is under active development. Its code, commands and file layout change often, without any compatibility guarantee.

Susan is an open source AI software factory: development agents work on your code in workflows. It starts each run of an [AWF](https://github.com/awf-project/cli) workflow in its own container, follows every run in one dashboard, and brings the questions the agents ask to a person of your team. The dashboard also keeps a Backlog, at `/backlog`, where you capture ideas and start the drafting of their change, and a board, at `/board`, where you accept, apply and archive each change. Its « Coûts » page, at `/costs`, shows the cost of the runs of a month in tokens and in euros, by project, by model and by change.

## Setups

| Setup | For | Runs on | Status | Guide |
|---|---|---|---|---|
| Workstation | A developer alone | Docker Compose (`compose.yaml`) | Available | `docs/lancer-un-run-en-local.md` |
| Homelab | A team sharing a few machines | MicroK8s, installed with Ansible (`nexus/infra/` of `heysusan/susan-dev`) and the chart `deploy/helm/nexus-factory` | Coming soon | `nexus/infra/bootstrap/README.md` and `docs/installer-et-mettre-a-jour.md` of `heysusan/susan-dev` |

The two setups run the same dashboard, operator and workflows. Only the engine that starts runs changes: Docker containers on a workstation, Kubernetes Jobs on the homelab cluster. Susan does not target larger clusters: beyond a homelab, a managed platform from a cloud provider fits better.

## Dashboard settings

| Setting | Content |
|---|---|
| `NEXUS_DASHBOARD_CORE_HOUR_EUR` | Price in euros of one reserved core for one hour, a decimal string, zero or more. Set it together with `NEXUS_DASHBOARD_GIB_HOUR_EUR`, or leave both unset: the cluster cost of a run then reads « tarif non configuré ». One without the other, or a malformed value, stops the dashboard at startup |
| `NEXUS_DASHBOARD_GIB_HOUR_EUR` | Price in euros of one reserved GiB of memory for one hour, a decimal string, zero or more; same rules as `NEXUS_DASHBOARD_CORE_HOUR_EUR` |
| `NEXUS_DASHBOARD_CHANGE_SOURCE` | Where « Prêt » validates the change of an item. `repo-dir` (default): in the working copy `NEXUS_DASHBOARD_REPO_DIR`, whatever the project of the item. `forge`: in the repository of the item on the forge, at the head of `NEXUS_DASHBOARD_STACK_BRANCH` (`main` when empty); it needs `FORGEJO_URL`, and an item whose project has no repository there fails with 422 `no_forge_repository`. Any other value stops the dashboard at startup. The chart sets `forge`, and `compose.yaml` sets `forge` when `FORGEJO_URL` is set |
| `NEXUS_DASHBOARD_REPO_DIR` | With `NEXUS_DASHBOARD_CHANGE_SOURCE=repo-dir`, the repository that holds `openspec/changes`, in which « Prêt » validates the change of an item, on the branch checked out there; `.` when empty |
| `NEXUS_DASHBOARD_SSO` | `true` when the dashboard sits behind the Forgejo sign-in: the pages offer the actions that start or cancel a run, and the server accepts those writes off a loopback host. `false` or empty: only a loopback host can start or cancel a run. Any other value stops the dashboard at startup. The chart sets it with `sso.enabled`; set it by hand only behind an authenticating proxy, since without one any client that reaches the dashboard can start and cancel runs |

## Operator settings

| Setting | Content |
|---|---|
| `NEXUS_OPERATOR_CORE_HOUR_EUR` | Price in euros of one reserved core for one hour, read by the operator on Kubernetes to compute the cluster cost of the spend of a project under its euro cap. Same rules as `NEXUS_DASHBOARD_CORE_HOUR_EUR`: set it together with `NEXUS_OPERATOR_GIB_HOUR_EUR` or leave both unset; one without the other, or a malformed value, stops the operator at startup. The chart fills both from `dashboard.costs.coreHourEur` and `dashboard.costs.gibHourEur`, the values of the dashboard rates. The Docker engine reads no rate: its runs reserve nothing, so their cluster cost is zero |
| `NEXUS_OPERATOR_GIB_HOUR_EUR` | Price in euros of one reserved GiB of memory for one hour; same rules as `NEXUS_OPERATOR_CORE_HOUR_EUR` |
| `NEXUS_OPERATOR_SWEEP` | Interval of the sweep pass, which among other things compares the spend of each project to its caps; 10 s when unset. It is at most one minute on both engines: a greater value stops the operator at startup. Neither `compose.yaml` nor the chart sets it |

## Change board

The board, at `/board`, reads the progress of a change on the forge repository that the operator declares for its project. On nexus, you declare it when you prepare the project, with the homelab tooling in `nexus/` of `heysusan/susan-dev`; the operator records the repository once. On Solo, you set `NEXUS_PROJECTS=<project>=<owner>/<repo>` in `compose.yaml`, then run `docker compose up -d`. A project without a repository, or with a repository on GitHub or GitLab, reads « progression inconnue », and its card stays in « Idée ».

Before « Accepter », you run the EGM review of the drafted change: the review by the seven reviewers of the Elephant-Goldfish Model, workflow `flow-review` of pack `openspec-tdd`. This follows the order of the `/flow:*` commands of pack `openspec-tdd` 0.11.0, where `/flow:review` and `/flow:resolve` come before `/flow:accept`. On a « Brouillon » card, the board offers « Faire relire », which launches `openspec-tdd/flow-review` in a run; `/flow:review <change>` stays available from Claude Code. A review costs seven agent calls, so the action is secondary and shows its estimate. The run commits `egm-review.md` and `egm-review.json` to `docs/propose-<change>`, and the card reads the counts of the review and its status from that file, for a review launched from the board or from the workstation alike.

Each card with a change links « Voir le change » to the change page, `/change?item=<id>`. Its section « Relecture » shows the status of the last review, the reviewed commit, the run and the link to the drafting branch, then the findings by severity (« Bloquant », « Non bloquant », « Détail ») and by reviewer. A finding whose label the dashboard does not classify reads « Non classé », with its raw label and severity. The page does not say whether the branch moved since the review: compare the reviewed commit with the head of the branch.

A review with blocking findings stops on a decision, filed as one request on « À traiter ». The request lists the blocking findings, links the change page, and offers « Accepter malgré les bloquants » (`proceed`), « Réviser le change » (`revise`) and « Abandonner le change » (`abandon`); your answer resumes the run with the input `egm_decision`. `proceed` starts nothing: you accept the change with « Accepter ». After `revise`, « Traiter les remarques » launches `openspec-tdd/flow-resolve` on the blocking findings, with the field « Corrections à apporter » optional; a text you type there replaces the findings. Run « Faire relire » again once the fixes are in. When the review record is not on the forge yet, the request shows the question of the pack and its raw options, and your answer still resumes the run.

In a run, the pack files its questions through the `ask` command of `.awf/commands.yaml`. When the clone has no such file, `nexus-agent` writes one with the line `ask: nexus-agent ask` and excludes it from git. A project that tracks its own `.awf/commands.yaml` adds that line itself:

```
ask: nexus-agent ask
```

Without it, the run log carries a warning, and the questions of the pack reach no request on « À traiter ».

The runner image (`deploy/runner/Dockerfile`) holds EGM v0.1.1 under `EGM_ROOT=/usr/local/share/egm`, where `flow-review` reads the reviewer prompts and the document standards.

A waiver lets a failed gate of a drafting workflow pass, marked as waived. A gate is a check step of such a workflow, `scope` of `flow-update` for example. You record a waiver in the section « Contrôles levés » of the change page, with « Contrôle » (the gate, in kebab-case), « Raison » and « Votre nom » (each on one line) and « Durée en jours » (1 to 30, 30 by default). The page lists the waivers of the change, newest first, with their expiry and validity. The rules are those of `/flow:waive`, with these differences:

- Each run started or resumed for the change receives its waivers valid that day in the reserved input `nexus.waivers`; `nexus-agent` writes them to `awf/waivers.yaml` under the git common directory of the clone before awf starts. `POST /runs` and `POST /items/{id}/runs` answer 400 `reserved_input` for any input named `nexus.*`.
- The dashboard registry and the workstation registry are separate: a waiver recorded with `/flow:waive` on the workstation does not reach the runs, and one recorded on the dashboard does not reach the workstation.
- A waiver cannot be revoked: it holds until its expiry.
- The author is the name you type in « Votre nom »; the dashboard checks no identity. The grant is logged with the item, the gate, the author, the expiry and the remote address, and only a page that may write (loopback host or `NEXUS_DASHBOARD_SSO`) offers the form.

An acceptance or an archive launched from the board pushes `docs/propose-<change>` and stops there: the card reads « Acceptation à fusionner » or « Archive à fusionner » and offers « Fusionner ».

After « Tout réaliser », the run pushes the build branch of the change without a pull request, and the card reads « Pull request à ouvrir » with the name of that branch and offers « Fusionner ». Pack `openspec-tdd` 0.11.0 names it `<type>/<name>` for a change named `<type>-<name>` (`feat/export-csv` for `feat-export-csv`) and `feat/<change>` for a change without a type; a change applied before 0.11.0 keeps `change/<change>`.

« Fusionner » starts a run of the workflow `merge-change` of pack `factory` on the branch of the card. The run merges `main` into the branch, then, for each hexagon of `.awf/factory.json`, installs the dependencies with its `deps` command and runs its `test` command, and pushes the branch. When the run ends, the dashboard asks the operator to merge the branch into `main` on the forge, fast-forward only, at the commit the run tested. The operator makes that merge with the forge token of the project; the agent of a run holds no forge token, and no run pushes `main`. Before the first merge from the board, enable « fast-forward » merges in the settings of each repository whose changes you merge there: without it, the forge refuses every merge, and the card says so.

After a merge, you delete no branch: the forge deletes `docs/propose-<change>` with its merge, and the build branch stays. A merge that fails reaches nothing of `main`: on a conflict or failing tests, the branch stays as it was; when `main` or the branch moved after the check, the forge merges nothing. The card shows the cause of the failure, with the link to the run, and « Fusionner » starts a new check.

A new change name starts with a type and a dash (`build-`, `chore-`, `ci-`, `docs-`, `feat-`, `fix-`, `perf-`, `refactor-`, `revert-`, `spike-`, `style-` or `test-`): the drafting of pack 0.11.0 stops on a new change without one. The « Nouvelle idée » form proposes `feat-` before the slug of the title. An idea captured earlier with an untyped name cannot be drafted: capture it again with a typed name, then close the old one. A change already drafted under an untyped name goes on through « Accepter », « Tout réaliser », the sync and the archive.

On nexus, and on a Solo stack with `FORGEJO_URL` set, « Prêt » validates the change in the repository of its card on the forge, at the head of `main`: the chart sets `NEXUS_DASHBOARD_CHANGE_SOURCE` to `forge`, and `compose.yaml` does the same when `FORGEJO_URL` is set. `openspec validate <change> --strict` runs on `openspec/config.yaml`, the folder of the change and the main spec of each capability the change touches, read at one commit. Any repository of the forge works, and a merge of the acceptance with « Fusionner » is seen at once, with no `git pull`. A card whose project has no repository on the forge fails with 422 `no_forge_repository`. On a Solo stack without `FORGEJO_URL`, « Prêt » validates the change in the working copy `NEXUS_DASHBOARD_REPO_DIR`, on the branch checked out there: after a merge of the acceptance, you run `git pull` in that copy, and until then « Prêt » fails with 422 `change_not_valid`.

## Model prices

`internal/costs/infrastructure/prices/prices.json` holds the price of each model in euros per million tokens: input, output and cache read, as decimal strings. Each entry is dated: it applies from its `since` date (`YYYY-MM-DD`, 00:00 UTC), and a run is priced with the latest entry of its model on or before its start. To record a change of price, add a new entry for the model with its `since` and its `source` (the provider's price page and the exchange rate used), and keep the old one so that past runs keep their price. The dashboard embeds the file and reads it at startup, so a change ships with the next release. A model absent from the file shows its tokens and reads « prix inconnu », with no amount.

## Budget

Each project can have a monthly cap in tokens, which counts the input, output and cache tokens of its runs, and a monthly cap in euros, which counts the model cost and the cluster cost of the same runs. Either cap can stay unset; a project without a cap has no limit. The spend starts from zero on the first day of each calendar month, at 00:00 UTC.

When the spend of the month reaches a cap, the operator cancels the queued, starting and running runs of the project with the cause `budget`, and every new run request of the project fails with 409 `budget_exhausted`, whichever client sends it: the dashboard, `susan` or another client of the operator. The operator compares the spend to the caps at each run request and at each pass of its sweep (`NEXUS_OPERATOR_SWEEP`, at most one minute). Between two passes, each running run of the project can cross the cap by up to one sweep interval of spend, plus the agent steps that end before its agent confirms the cancellation; the Budget page shows the spend above the cap as computed. Under a euro cap, a month that holds tokens of a model absent from `prices.json` makes a new run request fail with 503 `budget_unreadable`, whose hint gives the count of unpriced tokens: unset the euro cap, or update to a release whose price table holds the model.

You change the caps of a project on `/budget?project=<name>`, which also shows the gauge of the month, the history of the changes and the runs cancelled for budget this month. A change of cap follows the same rule as the start of a run: it is accepted from the dashboard on a loopback host, on the machine that runs it or through `nexusctl port-forward` on nexus, or behind the sign-in (`NEXUS_DASHBOARD_SSO`). Any other host answers 403 `sign_in_required`. The history records who, when, the old value and the new value; behind the sign-in, the author is the person it names; elsewhere the author is `local`. A change holds for the current month and the next ones. A run cancelled for budget does not restart by itself after a raise of the cap: you start a new run, or retry the resumption of a suspended run.

## Repository layout

| Folder | Content |
|---|---|
| `cmd/` | Commands and services of the product: `susan`, `nexus-dashboard`, `nexus-operator`, `nexus-agent`, `nexus-collector`, `nexus-plugin`, `nexus-exec` |
| `internal/` | Go code of the services |
| `dashboard/` | Web interface of the dashboard (TypeScript), bundled by `scripts/build-web.sh` |
| `api/` | OpenAPI and AsyncAPI contracts |
| `docs/` | Documentation of the product: usage, contracts, protocols, architecture |
| `packs/factory` | AWF workflows that apply OpenSpec changes with a test-first cycle |
| `deploy/` | Dockerfiles, Helm chart, cluster objects |
| `web/` | Project website (Hugo), in English and French |

The tooling of the nexus homelab cluster and `proxyctl` live in `nexus/` and `proxyctl/` of `heysusan/susan-dev`.

## Build and test

Run these commands from `susan/`, the root of the product.

```
go vet ./... && go test ./...      # go vet and go test on the whole module
npm --prefix dashboard install
npm --prefix dashboard run test    # tests of the web interface
hugo --source web                  # website, written to web/public/
```

## License

Susan is released under the Apache License 2.0, in the file `LICENSE` at the root of `heysusan/susan-dev`. AWF is a separate project, published under its own license.

## Contributing

`heysusan/susan` is a read-only mirror: the `split` job of `heysusan/susan-dev` cuts it from the `susan/` folder of that repository. Open your issues and pull requests on `heysusan/susan-dev`.
