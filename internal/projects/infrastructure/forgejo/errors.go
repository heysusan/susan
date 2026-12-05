package forgejo

// RequestError means a call to the forge did not complete: network, decoding. Op names the step; the cause is chained.
type RequestError struct {
	Op  string
	Err error
}

func (*RequestError) Error() string   { return "The call to the forge failed: see the cause." }
func (e *RequestError) Unwrap() error { return e.Err }

// StatusError means the forge answered with a status other than 2xx (401 or 403 for a token that cannot read, 404 for a
// repository or pull request that does not exist or that the token cannot see).
type StatusError struct{ Status int }

func (*StatusError) Error() string {
	return "The forge refused the request: check the token and the repository."
}

// FileTooLargeError means a file of the repository is larger than the adapter reads.
type FileTooLargeError struct{ Path string }

func (*FileTooLargeError) Error() string { return "A file of the repository is too large to be read." }

// TreeTooLargeError means a directory of the repository holds more files than the adapter reads. Dir names it.
type TreeTooLargeError struct{ Dir string }

func (*TreeTooLargeError) Error() string {
	return "A directory of the repository holds too many files to be read."
}
