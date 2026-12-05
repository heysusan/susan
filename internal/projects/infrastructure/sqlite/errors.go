package sqlite

// StorageError means the SQLite database failed. Op names the operation; the cause is chained.
type StorageError struct {
	Op  string
	Err error
}

func (*StorageError) Error() string   { return "The projects database failed: see the cause." }
func (e *StorageError) Unwrap() error { return e.Err }

// CorruptRecordError means a stored row no longer passes the invariants of the domain. Table and ID locate the row.
type CorruptRecordError struct {
	Table string
	ID    string
	Err   error
}

func (*CorruptRecordError) Error() string   { return "A stored record is invalid: see the cause." }
func (e *CorruptRecordError) Unwrap() error { return e.Err }
