# Architecture principles

These pages state the architecture principles that the Go and TypeScript code of Susan follows. A new change applies them; existing code converges towards them change by change. A departure from a principle is written down with its reason, in the change that makes it.

| Page | Covers |
|---|---|
| [Domain model](model.md) | Aggregates, entities, value objects, DTOs, identifiers, read models |
| [Events and buses](events-and-buses.md) | Commands, queries, events, side effects, who publishes an event |
| [Repositories and persistence](repositories.md) | Command and query repositories, aggregate versions, read models, in-memory and database adapters, migrations |
| [Errors](errors.md) | Error types, messages, wrapping, handling, what a person sees |
| [Testing](testing.md) | Levels of tests, contract suites, test data, time, thresholds |
| [Cross-cutting concerns](cross-cutting.md) | Layers, time, secrets, money, input, pagination, resilience, observability, duplication |

[The event-sourced model](../event-sourced-model.md) describes the target model of the aggregates of the dashboard and the operator. Open point 1 below sets it against these pages.

## Terms

- **Bounded context**: a part of the model with its own vocabulary and its own rules; in Susan, a Go package under `internal/` with `domain`, `application`, `infrastructure` and `ui` packages.
- **Aggregate**: a group of objects changed together under one set of rules (invariants), through one root.
- **Read model**: the state that a query returns, shaped for one reader.
- **Projection**: a read model built by applying events in order, which can be dropped and rebuilt.
- **Outbox**: a table written in the same transaction as the state, read by a separate loop that publishes its events.
- **Contract suite**: a set of tests written against a port and run against every adapter of that port.
- **Global stream of run events**: the ordered events of every run, which the operator serves to the dashboard.

## Open points

Each point below sets a principle against a decision taken or against the code as it stands. Its owner settles it before the code changes.

### Against a decision

1. **Source of truth of an aggregate.** [Repositories and persistence](repositories.md#where-a-read-model-comes-from) keeps the state of an aggregate in a versioned table, with its events written alongside, and allows a projection only for a read model that folds several aggregates. Decision 1 of [the event-sourced model](../event-sourced-model.md#decisions-already-taken) makes the stream of events the source of truth of every aggregate, rebuilt through projections and snapshots. Both store the version in the database; they differ on what is read to load an aggregate.
2. **Input out of range.** [Input](cross-cutting.md#input) replaces an out-of-range value by a default and logs a warning. A replaced value also hides the mistake of the caller. Whether the APIs of Susan replace or reject such a value is not decided.

### Against the code

3. **Versions.** No aggregate carries a version: the SQLite schemas of `projects` and of the operator have no `version` column, and `PRAGMA user_version` counts migrations only.
4. **Command and query split.** `application.ItemRepository` and `application.RequestRepository` (`internal/projects/application/ports.go`) mix loading, saving and listing in one port.
5. **Events.** No aggregate records events, and no event table or outbox exists. `domain.Item` exposes accessors read by the SQLite adapter and the board.
6. **Migrations.** The migrations of `projects` and of the operator run forward only, with no reverse.
7. **Amounts.** `internal/costs/domain/money.go` holds an amount as `Micros`, an integer of millionths of a euro, where [Money](cross-cutting.md#money) asks for a decimal value and a currency.
8. **Secrets.** Only the inputs of a run use an opaque type (`internal/operator/domain/inputs.go`). The forge token and the webhook secret are plain strings (`internal/projects/infrastructure/forgejo/config.go`).
9. **Clock.** `internal/agent/application/agent.go` and `internal/runs/application/merge.go` call `time.Now()` in an `application` package.
10. **Circuit breaker.** No call to another system goes through a circuit breaker.
11. **CI.** No workflow of `.forgejo/workflows` runs the tests: the four workflows check the infrastructure, mirror the repository, import pull requests and publish the website.
12. **Typed errors.** `domain.ParsePriority` returns a boolean instead of a typed error.
