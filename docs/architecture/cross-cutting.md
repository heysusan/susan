# Cross-cutting concerns

This page describes the rules that apply across every bounded context: layers, time, secrets, money, input, pagination, resilience, observability, duplication. The keywords MUST, MUST NOT, SHOULD and MAY follow RFC 2119. A bounded context is a part of the model with its own vocabulary and rules, one Go package under `internal/`; see the [terms](README.md#terms).

## Layers

- A `domain` package holds the model and its rules. It MUST NOT log, cache, notify, call another system or read the clock directly.
- An `application` package orchestrates a use case and its transaction, through ports.
- `infrastructure` and `ui` hold the technical concerns: adapters, middleware, HTTP handlers, integrations.
- Audit, cache invalidation, notifications and synchronisation with other systems react to domain events, in handlers (see [Events and buses](events-and-buses.md)).
- `internal/architecture_test.go` enforces the direction of the imports between layers and between contexts. A new boundary rule is added to that test.

## Time

- Date and time values are immutable. In Go, `time.Time` is passed by value.
- The current time comes from a clock port injected into the use case.
- Dates are stored in UTC and read as UTC.
- A date crosses a boundary in a fixed format: RFC 3339 for an instant, `YYYY-MM-DD` for a day. When the time zone matters to the reader, it travels next to the instant as an IANA name (`Europe/Paris`).
- A date read from input is parsed with an explicit format; a malformed value is an error.

## Secrets

- A token, a password, a key or a personal datum is held in an opaque type. Its `String()` and `GoString()` return `**SECRET**`, and its JSON encoding is empty, so a print, a log or a cache never shows it.
- The clear value leaves the opaque type through one named method (`Disclose`), so that every use can be found by a search.
- Encryption sits behind a cipher port; tests use an adapter that does not encrypt.
- An event MUST NOT carry a secret in clear. It carries the ciphered value or a reference to it.
- `reflect` and a debugger still read the value. The opaque type guards against an accidental print only.

## Money

- An amount is a decimal value and a currency, never a binary float.
- An amount crosses a boundary as a string: `{"amount": "29.99", "currency": "EUR"}`. In SQL it is bound as a string or a fixed-precision decimal; SQLite has no decimal type and stores the string.
- Arithmetic and comparison between two currencies fail.
- The web interface parses an amount from its string with a decimal library, and formats it through one formatter. `Number` and `parseFloat` are forbidden for amounts.

## Input

- Every value that comes from outside (an HTTP parameter, a request body, a webhook, an environment variable) is validated at the boundary that receives it.
- A list parameter has bounds: a page size between 1 and 100, 25 by default, a page from 1.
- An out-of-range value SHOULD be replaced by a safe default, with a warning logged under a stable error code. The answer MAY suggest the accepted range.

## Pagination

- Every paginated query has an explicit order that ends with a unique column (`created_at DESC, id ASC`), so pages stay stable.
- The columns a reader may sort or filter on are listed in the adapter; any other column is rejected.
- Offset pagination serves small sets and page jumps. A page past the end is an empty page with the total.
- Keyset pagination (a cursor) serves large or fast-changing sets. The cursor is opaque to the reader, and an invalid cursor is a validation error.
- The global stream of events is read by position, its natural cursor.

## Resilience

- A call to another system (the forge, the operator, the Mercure hub, a model provider) goes through a circuit breaker with three states: closed, open, half-open.
- Only infrastructure failures (timeout, unavailable service, network, exhausted resource) count toward opening the circuit. A validation, authentication or business error passes through unchanged.
- A protected call SHOULD have a fallback: cached data, a default, a retry later, or an error that says the service is unavailable.
- A retry applies to transient failures only, with exponential backoff and jitter, and each attempt is logged.
- The circuit logs each change of state and exposes its failure rate.

## Observability

- Logs are structured (`log/slog` in Go), with standard levels.
- A log entry carries the operation, the identifiers of the request and of the run when there is one, and its duration.
- Critical operations are traced with OpenTelemetry; spans carry the service name and version, the operation and the project.
- Logs and spans MUST NOT carry a secret or a personal datum in clear (see [Secrets](#secrets)).
- A test checks that an operation emits the log entries and metrics it is expected to emit.

## Duplication and extraction

- Duplication is removed from the fourth occurrence of the same pattern. An abstraction created for two or three occurrences is rejected in review.
- Four or more copies MAY stay when they live in different bounded contexts or are expected to diverge; a comment says why.
- A type with three or more concerns, or a function over 50 lines that mixes levels of abstraction, SHOULD be split into focused parts, injected through their constructor and tested on their own.
