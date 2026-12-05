package application

// Messages are stable; the context is in the typed fields.

// RunNotFoundError names a run that the runs port does not list.
type RunNotFoundError struct{ Run string }

func (*RunNotFoundError) Error() string { return "The run is not known." }

// ItemNotFoundError names an item that the items port does not list.
type ItemNotFoundError struct{ Item string }

func (*ItemNotFoundError) Error() string { return "The item is not known." }

// StorageError is a failure of a port; Err is its cause.
type StorageError struct {
	Op  string
	Err error
}

func (*StorageError) Error() string { return "The costs could not be read." }

func (e *StorageError) Unwrap() error { return e.Err }
