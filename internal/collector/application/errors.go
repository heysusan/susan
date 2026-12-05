package application

// CertificateError signale que l'opérateur présente un certificat non reconnu : la reconnexion ne peut pas aboutir.
type CertificateError struct{ Cause error }

func (e *CertificateError) Error() string {
	return "le certificat de l'opérateur n'est pas reconnu"
}
func (e *CertificateError) Unwrap() error { return e.Cause }

// ConnectionRefused signale que le collecteur ne peut pas joindre l'opérateur de façon définitive ; la cause est chaînée.
type ConnectionRefused struct{ Cause error }

func (e *ConnectionRefused) Error() string { return "le collecteur n'a pas pu joindre l'opérateur" }
func (e *ConnectionRefused) Unwrap() error { return e.Cause }

// JournalFull signale que les messages non acquittés occupent la limite du journal : le message n'est pas écrit.
type JournalFull struct{}

func (e *JournalFull) Error() string {
	return "le journal du collecteur est plein : l'opérateur n'a pas acquitté les messages déjà écrits"
}

// DrainTimedOut signale que le rattrapage s'est arrêté avant que l'opérateur ait tout acquitté. Pending est le nombre de
// messages que le journal garde encore ; la cause est chaînée.
type DrainTimedOut struct {
	Pending uint64
	Cause   error
}

func (e *DrainTimedOut) Error() string {
	return "le rattrapage s'est arrêté avant la livraison du journal à l'opérateur"
}
func (e *DrainTimedOut) Unwrap() error { return e.Cause }

// StateMissing signale que l'opérateur ne détient aucun fichier d'état pour le run, ou en a rendu un qui ne correspond
// pas à son empreinte. La cause, quand il y en a une, est chaînée.
type StateMissing struct{ Cause error }

func (e *StateMissing) Error() string {
	return "l'opérateur n'a pas rendu de fichier d'état utilisable pour ce run"
}
func (e *StateMissing) Unwrap() error { return e.Cause }

// FlowLost signale que le flux vers l'opérateur est tombé avant la réponse attendue ; la cause est chaînée.
type FlowLost struct{ Cause error }

func (e *FlowLost) Error() string { return "le flux vers l'opérateur est tombé avant sa réponse" }
func (e *FlowLost) Unwrap() error { return e.Cause }
