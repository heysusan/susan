# Event-sourced model of Susan

- Status: draft 2, 2026-12-01. First review folded in.
- Scope: the bounded contexts and aggregates of the dashboard and the operator, how they record their changes, and how the dashboard learns what the operator and the forge do.
- Not a change: an OpenSpec change follows once this note is reviewed.

## Decisions already taken

These decisions come from the owner of the project on 2026-12-01. This note does not reopen them.

1. The aggregates of Susan are written in event sourcing: each change of an aggregate is an event appended to its stream, and the stream is the source of truth. Projections and snapshots give the latest state quickly, with eventual consistency (a read can lag behind the last write for a short, bounded time).
2. The operator provides the dashboard with one global stream of run events. It replaces the poll of `GET /v1/runs` every 5 s.
3. The dashboard learns the facts of the forge from one instance-wide Forgejo webhook, deduplicated by its `X-Forgejo-Delivery` header, from the events of the operator for its own writes, and from a slow reconciliation per repository. It no longer reads every repository of the forge every minute.
4. On the cluster, PostgreSQL stores the event journal of the operator and the event store of the dashboard. The Solo edition keeps SQLite.

## Terms used in this note

- **Bounded context**: a part of the model with its own vocabulary and its own rules; here, a Go package under `internal/` with a `domain` package.
- **Aggregate**: a group of objects changed together under one set of rules (invariants), through one root.
- **Stream**: the ordered events of one aggregate, numbered from 1 without gaps.
- **Projection**: a read model built by applying events in order; it can be dropped and rebuilt from the streams.
- **Snapshot**: the state of an aggregate at a given version, stored to avoid replaying its whole stream.
- **Outbox**: a table written in the same transaction as the events, read by a separate loop that publishes them; a message is never lost between the write and the publication.
- **Card**: the dashboard term for an item of the backlog or the board.

## What the code holds today

Read on `main` at `9068f939` with `go list` (imports), the types and methods of each `domain` package, and the ports of each `application` package. The TypeScript of the dashboard and the history of the files are not covered.

### Bounded contexts

| Context | Process | Aggregates | Storage |
|---|---|---|---|
| Run execution (`internal/operator`) | operator | `Run` (`domain/run.go:124`): lifecycle, reservation, heartbeats, steps, losses, sequence numbers. `Preparation` (`domain/project.go:88`): the preparation steps of a repository, computed again from the cluster. `Consumption`: append only. | `WorkflowRun` custom resource on the cluster, JSON in SQLite in Docker mode; usage in a ConfigMap `nexus-usage-<run>` or a SQLite table |
| Work management (`internal/projects`) | dashboard | `Item` (`domain/item.go:77`): project set once, priority, final closure, milestone. `Request` (`domain/request.go:57`): a question of a run, answered once. | SQLite tables `items`, `item_blockers`, `requests`, `states`, `confirmations`, `run_links`, `favorite_clients` (`infrastructure/sqlite/db.go`) |
| Run tracking (`internal/runs`) | dashboard | `Run`, a read model of the operator run | Memory only, lost at restart |
| Costs (`internal/costs`) | dashboard | `PriceTable`: complete prices, no duplicate | Configuration |
| awf serve servers (`internal/servers`) | Caddy edition only | `Server` | Not used by `nexus-dashboard` |

Packages without aggregate: `agent` (messages of the pod), `collector` (no `domain` package), `susancli` (a reader of the dashboard API). Support packages: `agentproto` (the published language between the pod, the collector and the operator), `repoprep`, `factoryruntime`, `workspace`, `podexec`.

No context imports the domain of another one. Inside the dashboard process, `projects`, `runs` and `costs` talk through ports and the adapters of `cmd/nexus-dashboard/wiring/` (`RunFacts`, `CostRuns`, `EstimateCosts`), without network. The dashboard calls the operator over HTTP through `wiring.Operator` (`wiring/wiring.go:40`).

### What makes the current model costly

- The status of an item is computed again at each read (`ComputeStatus`, `domain/status.go:44`), from confirmations, `run_links`, one HTTP call to the operator per linked run, and in-memory caches of the forge.
- The same fact comes from two sources: the projection of `runs`, polled every 5 s, and direct calls of `projects` to the operator (`wiring.RunActivity`, `wiring/wiring.go:75`).
- `SyncRuns` derives run events by comparing two polls (`internal/runs/application/sync.go`). Two transitions between two polls merge into one, and events pulled before publication are lost when the Mercure hub is down (`sync.go:85`).
- `ForgeSync` reads every followed repository at each tick (`NEXUS_DASHBOARD_REFRESH`, one minute by default).
- `item.status_changed` is published only for actions that go through the projects service, not for a merged pull request or a finished run.
- The only part of Susan that is event based already is the gRPC channel from the pod to the operator (`api/agent/nexus/agent/v1/agent.proto`): its messages carry a sequence number per run, without gaps, used for acknowledgement and replay.

### Defects found on the way

Each of them is fixed on its own, before or during this work:

1. `ForgeSync.ByBranch` (`internal/projects/application/forgesync.go:303`) matches the pull requests of every repository on the branch name alone: two repositories with a branch `feat/x` share the state of one pull request.
2. The chain of resumed runs is stored twice: `run_links.root` and `WorkflowRun.spec.resume.predecessor`.
3. The usage relayed to the dashboard by `POST /runs/{id}/usage` is ignored.
4. The AWF state file exists in three copies.
5. `items.project` holds either a cluster project name or `owner/repo`.

Points 2 to 5 come from a second reading of the code and are not checked again in this draft.

## Target model

### The event store of the dashboard

One append-only table, in PostgreSQL on the cluster and in SQLite in the Solo edition. Both adapters serve one port and pass one contract test suite. The operator journal uses the same table shape in its own database.

| Column | Content |
|---|---|
| `stream` | Aggregate type and id, such as `card:01J…` |
| `version` | Position in the stream, from 1, unique with `stream` |
| `type` | Event name, such as `CardCreated` |
| `data` | JSON payload, versioned by its type |
| `at` | Time of the event |
| `position` | Global position: `bigint` identity in PostgreSQL, `INTEGER PRIMARY KEY AUTOINCREMENT` in SQLite |

An append states the version it expects; a different current version fails the write (optimistic concurrency). No framework: the store is a Go package, tested like the other adapters.

In PostgreSQL, two concurrent transactions can commit their positions out of order: position 12 becomes visible after position 13, and a reader that asked for the events after 12 never sees it. Each append therefore takes `pg_advisory_xact_lock` on one fixed key before it writes, which serializes the appends; the rate of Susan (a few events per second) stays far below what one serialized writer handles. SQLite has one writer, so the problem does not arise there. After its commit, an append runs `NOTIFY` on one channel, so the publisher loop and the global stream of the operator wake up without polling.

Snapshots go to a second table (`stream`, `version`, `state`). I propose one snapshot every 100 events of a stream, taken after the append, and dropped when the shape of the aggregate changes: the stream stays the source of truth, and a snapshot is only a cache.

### Aggregates per context

| Context | Aggregate | Events (first list) |
|---|---|---|
| Work management | Card (today `Item`) | `CardCreated`, `CardCategorized`, `CardDescribed`, `CardPrioritized`, `CardAssignedToProject`, `CardAttachedToMilestone`, `CardConfirmed`, `ChangeDrafted`, `ChangeAccepted`, `RunLinked`, `PullRequestOpened`, `PullRequestMerged`, `BranchMerged`, `DraftingBranchDeleted`, `ManualItemValidated`, `ChangeArchived`, `CardClosed` |
| Work management | Request | `RequestOpened`, `RequestAnswered`, `RequestOverdue` |
| Work management | Project (missing today) | `ProjectRegistered`, `RepositoryAttached`, `ProjectPrepared` (received from the operator) |
| Design | Event Storming board, per project | per card and per lane, from the change `event-storming-board` |
| Design | Example map, per idea | from the change `example-mapping-board` |
| Refactoring | Prerequisite graph (Mikado) | from the change `mikado-refactoring` |
| Run execution (operator) | Run | the events the operator already receives from the collector, plus its own transitions |

The Card aggregate holds only what it decides: category, description, confirmation, project, priority, milestone, manual checks, closure. The status and the column of a card become a projection that folds the events of the card, of its requests, of its runs and of its blockers, under the same rules as `ComputeStatus` today. A test replays both and compares them during the migration.

`ManualItemValidated` records a person who checks a Definition of Done criterion marked `Verified by: Manual`: archiving fails while one stays open, and the board has no way to check it today. `DraftingBranchDeleted` records the removal of a `docs/propose-…` branch, which blocks sync and archive while it stays on the forge.

The operator stays the owner of the cluster project (namespace, accounts, credentials). The Project aggregate of the dashboard holds the client and repository side (`owner/repo`, client, favorites, milestones) and refers to the cluster project by its attributed id, received through the global stream.

Each card has a category, and the category sets the state machine of the card through a registry of lifecycles (steps, AWF workflow of each step, human acts, column of the board):

| Category | Workflow |
|---|---|
| Feature | openspec-tdd |
| Bug | change `bug-fix-workflow` |
| Refactoring | Mikado, change `mikado-refactoring` |
| Exploration | `flow-explore` |
| Reverse engineering | `flow-recover`, planned for openspec-tdd 0.14.0 and not written yet (0.12.0 ships its skills); it is to fill the Event Storming board, then create Refactoring cards |

The design phase of a card gathers three workshops: the Event Storming board of the project, the example map of the idea, and links to the screens of gladia. gladia keeps its own bbolt store and its own hub; the card holds links, not the screens.

### Projections

| Projection | Reads | Serves |
|---|---|---|
| Board | Card, Request, Project, run events | Columns, priority, client, milestone, filters |
| Clients | Project, Card | The client > project page |
| Card design | Card and the three workshops | The design phase of a card |
| Runs | The global stream of the operator | `projects` and `costs`, instead of HTTP calls to the operator |
| Costs | Runs, price table | Cost per project, change and month |

Each projection stores its state and the last global position it applied, in the same transaction. A projection rebuilds from position 0 when its code changes. Its lag is the difference between the last position of the store and its own, exposed by the readiness check.

### Outbox to Mercure

The outbox is the event store itself: a publisher loop reads the events after the last published position and sends them to the hub, then records the position. An event reaches the hub at least once; the page applies an event whose position is above the last one it applied, and ignores the others. The page applies the payload instead of reading the REST API again. The publisher sends each event with its global position as the Mercure event id: a page that reconnects with `Last-Event-ID` gets what it missed from the history of the hub, and reads the projection again only when the hub no longer holds that id.

### The global stream of the operator

The operator records each run event in an append-only journal, the same events it receives numbered from the collector and its own transitions (admitted, reserved, lost, finished). It serves them on:

```
GET /v1/events?after=<position>
```

as one JSON object per line, on a connection that stays open. The position is the place of the event in this journal. After a cut, the dashboard reconnects with its last position. When that position is older than the journal keeps, the operator answers `410`, and the dashboard reads `GET /v1/runs` once, then follows the stream from the position that answer gives.

I rejected the `resourceVersion` of a watch on `WorkflowRun`: it gives successive states, not events, so the dashboard would still compare states, and MicroK8s answers `410` more often than etcd after a compaction or a restart.

Where the journal lives on the cluster is open (question 1).

### The forge

- One instance-wide Forgejo webhook sends the `push`, `create`, `delete` and `pull_request` events to one route of the dashboard. A created or deleted branch counts: a drafting branch left on the forge blocks sync and archive. `X-Forgejo-Delivery` is the idempotency key: a delivery already applied is acknowledged without a new event.
- The events of the operator cover its own writes: branches pushed by runs, pull requests it opens, repository preparations.
- A slow reconciliation reads, on a long period (hourly as a starting point), only the repositories that hold an open card, and one repository on demand when one of its cards shows facts older than that period. It appends the events of what the webhook missed.

## Migration

1. Fix `ForgeSync.ByBranch` and the other defects that block a correct replay.
2. Load test on the current model: 10,000 cards and 300 repositories, to measure the read time of the board and the cost of `ForgeSync`. The same test then runs on each new step.
3. Event store, outbox and publisher loop, with the Runs projection fed by the global stream of the operator; `SyncRuns` and `wiring.RunActivity` go away.
4. Card and Request as event-sourced aggregates. An import writes, for each existing item, the events that rebuild its current state; a test compares `ComputeStatus` on the old tables with the fold of the new streams, card by card.
5. Board and Clients projections; the old tables are dropped once the comparison has held on the cluster for a set period.
6. The Forgejo webhook and the slow reconciliation, then the removal of the minute poll.
7. The design workshops and the card categories, change by change.

## Open questions

1. Settled on 2026-12-01: the operator keeps its event journal in PostgreSQL on the cluster (decision 4), in a shared PostgreSQL cluster run by CloudNativePG on nexus: namespace `databases`, cluster `pg-shared`, PostgreSQL 17, two instances with failover, a Longhorn storage class with one replica per volume, backups by volume snapshots. The infrastructure of the homelab (Ansible role `cnpg` under `nexus/infra/`) installs it, not the chart of Susan. What follows from it:
   - the database and the role `susan` are declared in that cluster (a `Database` resource and a managed role); Susan only receives its connection string through a Secret, on `pg-shared-rw.databases.svc:5432`;
   - the network policies open port 5432 of the namespace `databases` to the operator and the dashboard in `nexus-system`; the dashboard policy (`dashboard.networkPolicy`) needs that egress;
   - the database of Nextcloud moves to the same cluster, from the Nextcloud project; its former server is then removed;
   - two instances remove the single point of failure, with a short write cut during a failover: the operator and the dashboard retry an append that fails on a lost connection;
   - the store stays behind its port, so that a move to a server of its own later changes the connection string and the deployment, not the code.
2. How long the operator journal keeps events, which sets how often the dashboard reads everything again.
3. The snapshot period of 100 events is a starting guess, to check with the load test.
4. Settled on 2026-12-01: gladia stays the source of truth of the design (tokens, design systems, screens), and the change `design-penpot` is abandoned.
5. Whether the cards keep their current ids through the import, so that links in pull requests and issues stay valid.
6. Settled on 2026-12-01: the changes are frozen since 2026-11-30 until Susan is usable daily, and the change drawn from this note is an exception to that freeze.
