# Domain model

This page describes the kinds of objects that a `domain` package of Susan holds, and the rules each kind follows. A bounded context (a part of the model with its own vocabulary and rules, one Go package under `internal/`) owns its `domain` package; see the [terms](README.md#terms). The keywords MUST, MUST NOT, SHOULD and MAY follow RFC 2119.

## Kinds of objects

| Kind | What it is | Mutability |
|---|---|---|
| Aggregate | A cluster of objects changed together under one set of rules (invariants), through one root | Mutable, through the methods of its root only |
| Entity | An object with an identity that lives inside an aggregate | Changed only by the root of its aggregate |
| Value object | A value that a plain string or number does not describe well enough: an identifier, a price, a priority, a date range | Immutable |
| Data transfer object (DTO) | A behaviourless structure that carries data across a boundary: an HTTP body, a message of the gRPC channel, a row read from a table | Immutable |
| Read model | The state that a query returns, shaped for one reader (a page, an API answer) | Immutable for its reader |

## Aggregates

- An aggregate MUST keep its invariants after every method of its root. A method that would break one returns an error and leaves the aggregate unchanged.
- Code outside the aggregate MUST NOT change an entity of the aggregate directly. In Go, the fields that carry state are unexported, and the root exposes methods named after the business operation (`AssignProject`, `AttachMilestone`, `Close`).
- An aggregate MUST have exactly one identifier, a value object (see [Identifiers](#identifiers)).
- An aggregate MUST NOT expose accessors whose only purpose is to feed a read model. The command repository persists the recorded events and rebuilds the aggregate from stored data through a constructor of the `domain` package reserved for the infrastructure; readers use the query repository.
- Each method that changes the state records a domain event (see [Events and buses](events-and-buses.md)). The aggregate never publishes it: the command repository releases the recorded events when it saves the aggregate.

`internal/projects/domain/item.go` follows the first three rules for `Item`: the project is set once, the closure is final, and `ProjectAlreadySetError` or `ItemClosedError` report a violation. It does not follow the last two yet: `Item` exposes accessors (`Title()`, `Priority()`, `BlockedBy()`) that the SQLite adapter and the board read, and it records no event.

## Value objects and DTOs

- Value objects and DTOs MUST be immutable. In Go, a value object is a named type or a struct passed by value, built by a constructor that validates its input.
- A constructor MUST reject an invalid value with a typed error (see [Errors](errors.md)) instead of returning a zero value. `domain.NewItem` returns `InvalidItemError` or `UnknownPriorityError`; `ParsePriority` returns a boolean and does not follow this rule yet.
- A DTO MUST NOT carry behaviour beyond its encoding. It lives in the layer of the boundary it crosses: `ui` for an HTTP body, `infrastructure` for a row or a wire message.

## Identifiers

- Each identifier is its own type (`ItemID`, `RequestID`, `RunID`) in every signature of the domain.
- An identifier type SHOULD provide: a constructor that validates a given string, a constructor that generates a new value when Susan creates the identifier, a comparison, and its string form.
- A generated identifier is a UUID or a ULID; a code (a short readable string such as a project name) MAY serve as identifier when the business already names the thing.
- An identifier that another system attributes keeps the form of that system. The cluster project id `prj-xxxxxxxx` is one: Susan records it and never derives it from `owner/repo`.

## Read models

A read model belongs to the query side. It holds what one page or one API answer needs, and nothing that only the command side uses. It MAY repeat data of several aggregates. Where it comes from is covered in [Repositories and persistence](repositories.md#where-a-read-model-comes-from).
