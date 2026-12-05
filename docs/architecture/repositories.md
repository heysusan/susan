# Repositories and persistence

This page describes how an aggregate is loaded and saved, how a reader gets its data, and how the schema of a store evolves. The [terms](README.md#terms) of the architecture pages are defined in the index. The keywords MUST, MUST NOT, SHOULD and MAY follow RFC 2119.

## Command and query repositories

| | Command repository | Query repository |
|---|---|---|
| Purpose | Load an aggregate to change it, then save it | Return read models |
| Methods | `Get(ctx, id)`, `Save(ctx, aggregate)` | `Get(ctx, id)`, `List(ctx, filter, page)`, and methods named after a business need (`ListOfProject`) |
| Events | Releases, persists and publishes the events of the aggregate | MUST NOT handle or publish events |
| Transactions | One explicit transaction per `Save`, rolled back on any error | None |

- Command and query repositories MUST be separate ports, and separate adapters.
- A repository handles one aggregate type.
- A query repository MUST NOT depend on the command repository, and the reverse.
- Parameters are identifiers and value objects. Results are domain objects or read models.
- A repository translates every error of its store into a typed error of its context, and keeps the original as its cause (see [Errors](errors.md)). A missing aggregate is a `NotFound` error of the context, a version conflict a `Conflict` error.
- The ports live in the inner layers and the adapters in `infrastructure` (`internal/architecture_test.go` checks the direction of the imports). Each context names its adapters after their store: `sqlite`, `postgres`, `memory`.

## Versions and optimistic concurrency

- Every aggregate MUST carry a version, an integer that starts at 1 with its first event and grows by one with each event.
- The version MUST be stored in the database with the state of the aggregate.
- Each event carries the version it produces. When the command repository applies an event, it MUST check that the stored version is the one before the event. With a hypothetical `cards` table (no table of Susan carries a version yet):

  ```sql
  UPDATE cards
     SET priority = $2, version = $3
   WHERE id = $1
     AND version = $3 - 1
  ```

  A count of affected rows other than one means that another process saved the aggregate in between. The repository rolls the transaction back and returns a `Conflict` error; the use case MAY load the aggregate again and retry.
- The creation of an aggregate inserts it with version 1.

## Where a read model comes from

Two layouts are allowed. The choice is made per aggregate.

**Shared storage, without projection.** When a read model derives from the state of one aggregate alone, the command and query repositories share one table:

- On `Save`, the command repository applies each released event to the table, under the version check above, then has the events published.
- On `Get`, the command repository reads the same table and rebuilds the aggregate through a constructor of the `domain` package reserved for the infrastructure.
- The query repository only reads that table.
- No projector and no second table exist for this read model. A read sees the last committed write.

**Projection.** When a read model folds the events of several aggregates (the column of a card depends on its runs, its requests and its blockers), a projection builds it from the published events and stores the last position it applied. A read can then lag behind the last write; the lag MUST be bounded and observable.

## In-memory repositories

- Each port has an in-memory adapter (a store held in the memory of the process), used by the tests of the `application` layer and by the development setup. `internal/projects/infrastructure/memory` and `internal/runs/infrastructure/memory` are such adapters.
- When a context uses shared storage, its in-memory command and query repositories share one store instance, keyed by the identifier of the aggregate, and that store holds the read models.
- An in-memory adapter MUST behave like the persistent ones, version checks and typed errors included. One contract suite per port (a set of tests written against the port, run against every adapter) checks this; `internal/projects/infrastructure/contract` is the suite of the ports of `projects`.
- Each test starts from an empty store, filled by fixtures or test data builders.

## Database adapters

- SQL uses bound parameters for every value. `PRAGMA` statements, which take no parameters, are the only exception.
- A command adapter checks the count of affected rows of every write.
- A row read from the store MUST be validated before it becomes a domain object. A row that no longer passes the invariants is reported as corrupt (`CorruptRecordError` in `internal/projects/infrastructure/sqlite`).
- A query that returns one row uses a limit. A list is paginated (see [Cross-cutting concerns](cross-cutting.md#pagination)).
- Connections come from a pool injected at startup, and are never opened per call.

## Migrations

- The schema of a store changes only through numbered migrations, kept in the `infrastructure` adapter of the context that owns the tables.
- Each migration makes one change and runs in a transaction: all of it applies, or none.
- A migration that moves data MUST be idempotent.
- Each migration MUST provide its reverse, and the reverse is tested.
- The store records the migrations it applied. The SQLite adapter of `projects` keeps the count in `PRAGMA user_version` (`internal/projects/infrastructure/sqlite/db.go`).
