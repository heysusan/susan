package journal

// OpenFailed signale que le dossier du journal n'a pas pu être ouvert ou relu ; la cause est chaînée.
type OpenFailed struct{ Cause error }

func (e *OpenFailed) Error() string { return "le journal du collecteur n'a pas pu être ouvert" }
func (e *OpenFailed) Unwrap() error { return e.Cause }

// WriteFailed signale qu'une écriture, une synchronisation ou une suppression de segment a échoué ; la cause est chaînée.
type WriteFailed struct{ Cause error }

func (e *WriteFailed) Error() string { return "le journal du collecteur n'a pas pu être écrit" }
func (e *WriteFailed) Unwrap() error { return e.Cause }

// ReadFailed signale qu'un segment n'a pas pu être relu ; la cause est chaînée.
type ReadFailed struct{ Cause error }

func (e *ReadFailed) Error() string { return "le journal du collecteur n'a pas pu être relu" }
func (e *ReadFailed) Unwrap() error { return e.Cause }

// EmptyRecord signale un message sans contenu : un enregistrement vide ne se distingue pas d'une fin de segment à zéro.
type EmptyRecord struct{}

func (e *EmptyRecord) Error() string { return "un message vide ne s'écrit pas au journal" }

// RecordTooLarge signale un message qui ne tient pas dans un segment. Size est la taille de l'enregistrement, en octets.
type RecordTooLarge struct{ Size int }

func (e *RecordTooLarge) Error() string {
	return "le message dépasse la taille d'un segment du journal"
}
