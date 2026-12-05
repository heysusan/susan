# Events and buses

This page describes how the code of Susan states an intention, records a fact, and triggers an effect outside the system. The [terms](README.md#terms) of the architecture pages are defined in the index. The keywords MUST, MUST NOT, SHOULD and MAY follow RFC 2119.

## Three kinds of messages

| Kind | Meaning | Named | Handlers |
|---|---|---|---|
| Command | An intention to change the state of the system | Imperative verb: `AcceptChange`, `CancelRun` | Exactly one |
| Query | A request for data, with no change of state | Noun of the data: `BoardColumns`, `RunsOfProject` | Exactly one |
| Event | A fact that already happened | Past tense: `ChangeAccepted`, `RunCancelled` | Zero, one or several |

A fourth kind, the side effect, is described [below](#side-effects).

## Commands

- A command handler MUST depend on repository ports, never on an adapter.
- A command handler SHOULD check the business rules before it changes anything, and returns a typed error when one fails.
- A command handler returns nothing, or the identifier of what it created. It returns no read model.
- A command handler SHOULD run in one transaction of the store of its aggregate.

## Queries

- A query MUST NOT change any state, and its handler MUST NOT record or publish an event.
- A query handler depends on query repository ports and returns read models.
- A query result MAY be cached.

## Events

- An event MUST be immutable and MUST carry everything a handler needs, so that no handler reads the aggregate again to understand it.
- An event MUST carry the identifier of its aggregate and the version of the aggregate that the event produces (see [Repositories and persistence](repositories.md#versions-and-optimistic-concurrency)).
- An event SHOULD carry the time it happened, read from the clock port of its context.
- A new version of an event payload SHOULD stay compatible with the previous one, and a handler MAY accept several versions of an event.
- Events cross bounded contexts. A context reacts to the event of another context through its own handler, and never imports the `domain` package of the other context (`internal/architecture_test.go` enforces this).

### Who publishes an event

- An aggregate records its events in a private list and releases them when asked. It MUST NOT publish them, and it MUST clear the list once released.
- A use case MUST NOT depend on the event bus and MUST NOT publish an event. It calls the command repository.
- The command repository MUST release the events of the aggregate, persist them with the state, and publish them only once the persistence succeeds. An event whose persistence fails is never published.
- The publication MUST NOT be lost when the process stops between the commit and the publication. [The event-sourced model](../event-sourced-model.md#outbox-to-mercure) meets this rule with an outbox (a table written in the same transaction as the state, read by a separate loop that publishes its events at least once, in order).

## Event handlers

- An event handler SHOULD be idempotent, since the outbox delivers an event at least once: a second delivery changes nothing.
- An event handler SHOULD NOT call another event handler. It MAY record new events through a command.
- An event handler SHOULD handle and log its own failures, with the identifier of the event in the context of the log entry.

## Side effects

A side effect acts outside the business state: a push notification through ntfy, a message on the Mercure hub, an email. It is neither a command, since it changes no aggregate, nor an event, since it describes something to do.

- A side effect MUST NOT change the business state.
- A side effect is named with an imperative verb: `NotifyRequestOverdue`, `PublishBoardUpdate`.
- A side effect is triggered by an event handler, at once or at a given time ("remind the person 24 hours before the deadline of the request").

## Buses in a Go process

A bus is a port of the `application` layer, one per kind of message. Between the dashboard and the operator, the global stream of run events (the ordered events of every run, which the operator serves to the dashboard) carries the events of the operator.
