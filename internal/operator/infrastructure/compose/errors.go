package compose

// NoFileError: the request names no Compose file.
type NoFileError struct{}

func (*NoFileError) Error() string { return "no compose file to convert" }

// LoadError: compose-go could not read, merge or interpolate the files. The cause says where.
type LoadError struct {
	Files []string
	cause error
}

func (*LoadError) Error() string   { return "the compose files cannot be loaded" }
func (e *LoadError) Unwrap() error { return e.cause }

// NoServiceError: the files load but no service is active, for instance when every service sits in an unselected profile.
type NoServiceError struct{ Files []string }

func (*NoServiceError) Error() string { return "the compose files hold no active service" }
