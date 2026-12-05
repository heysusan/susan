# Errors

This page describes how the Go and TypeScript code of Susan reports, wraps and shows a failure. The keywords MUST, MUST NOT, SHOULD and MAY follow RFC 2119.

## Error types

- Each failure that a caller can handle has its own type, named after the problem: `ItemClosedError`, `AlreadyAnsweredError`, `StorageError`. A Go function MUST NOT return a bare `errors.New` or `fmt.Errorf` value that a caller has to compare by its text.
- In TypeScript, the code MUST throw only subclasses of `Error` that belong to Susan, named after the problem, even for a guard on a value or a configuration error. It never throws a string, a plain object, a bare `Error` or a native class (`TypeError`, `RangeError`).
- The domain errors of a context live in its `domain` package (`internal/projects/domain/errors.go`). The errors of an adapter live in that adapter (`internal/projects/infrastructure/sqlite/errors.go`).

## Messages and context

- The message of an error is a constant sentence. It MUST NOT contain interpolated data. The context goes in typed fields:

  ```go
  type SelfLinkError struct {
  	ItemID ItemID
  	Field  string
  }

  func (*SelfLinkError) Error() string {
  	return "An item cannot be its own parent or its own blocker."
  }
  ```

- A log entry carries the fields of the error as structured attributes, next to its message.

## Wrapping

- An error that converts another one MUST keep it as its cause: an `Err` field returned by `Unwrap()` in Go, the `cause` option in TypeScript. `StorageError` in `internal/projects/infrastructure/sqlite` does so.
- An adapter translates the errors of its store or remote service into errors of its context. A use case never sees a `*sqlite.Error` or a `*url.Error`.
- An error raised by the runtime or a library (`json.Unmarshal`, `strconv.Atoi`, `JSON.parse`) is converted, with its cause, when it describes an expected case such as malformed input.

## Handling

- A handler of an error MUST do something with it: replace it with a value, retry, compensate, or translate it. A handler that only discards an error is forbidden.
- Code MUST NOT recover every error (a `recover()` in Go, a `catch (e: unknown)` in TypeScript) except at a boundary: the HTTP handler of the server, the loop of a worker, the adapter of a transport.
- Infrastructure failures (timeout, unavailable service, closed connection) and business errors are kept apart: only the first ones count toward a retry or a circuit breaker (see [Cross-cutting concerns](cross-cutting.md#resilience)).

## What a person sees

- A page or an API answer MUST NOT show a stack trace, the message of an internal error, or internal data.
- A message shown to a person says what happened, why, and what to do. "An error occurred" alone is not a message.
- An API error answer carries a stable code (`no_forge_repository`, `change_not_valid`) that the page maps to its text.
