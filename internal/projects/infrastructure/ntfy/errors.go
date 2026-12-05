package ntfy

// SendError means the message did not reach the server. Op names the step; the cause is chained.
type SendError struct {
	Op  string
	Err error
}

func (*SendError) Error() string   { return "The ntfy message could not be sent: see the cause." }
func (e *SendError) Unwrap() error { return e.Err }

// RejectedError means the server answered with a status other than 2xx (401 for a missing or wrong token, 403 for a topic
// that the token cannot publish to).
type RejectedError struct{ Status int }

func (*RejectedError) Error() string {
	return "The ntfy server rejected the message: check the topic and the token."
}
