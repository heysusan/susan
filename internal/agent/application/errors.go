package application

// LaunchFailed signale qu'awf n'a pas pu démarrer ; la cause est chaînée.
type LaunchFailed struct{ Cause error }

func (e *LaunchFailed) Error() string { return "nexus-agent n'a pas pu lancer awf" }
func (e *LaunchFailed) Unwrap() error { return e.Cause }

// RecipientRefused signale que le destinataire ne peut pas être joint de façon définitive, par exemple parce que son
// certificat n'est pas reconnu : se reconnecter n'y change rien. La cause est chaînée.
type RecipientRefused struct{ Cause error }

func (e *RecipientRefused) Error() string {
	return "nexus-agent ne peut pas joindre le destinataire de ses messages"
}
func (e *RecipientRefused) Unwrap() error { return e.Cause }

// RecipientAbsent signale que le destinataire n'a pas répondu pendant le délai de démarrage : awf n'est pas lancé. La
// cause du dernier essai est chaînée.
type RecipientAbsent struct{ Cause error }

func (e *RecipientAbsent) Error() string {
	return "le destinataire des messages du run ne répond pas : awf n'est pas lancé"
}
func (e *RecipientAbsent) Unwrap() error { return e.Cause }

// RestoreFailed signale que le fichier d'état du run à reprendre n'a pas pu être obtenu du destinataire ou restauré :
// awf n'est pas lancé. La cause est chaînée.
type RestoreFailed struct{ Cause error }

func (e *RestoreFailed) Error() string {
	return "le fichier d'état du run à reprendre n'a pas pu être restauré : awf n'est pas lancé"
}
func (e *RestoreFailed) Unwrap() error { return e.Cause }

// StateInvalid signale que le fichier d'état rendu par le destinataire n'a pas la taille ou l'empreinte annoncées.
type StateInvalid struct{}

func (e *StateInvalid) Error() string {
	return "le fichier d'état reçu du destinataire ne correspond pas à son empreinte"
}

// StateTimedOut signale que le destinataire n'a pas rendu le fichier d'état dans le délai de démarrage.
type StateTimedOut struct{}

func (e *StateTimedOut) Error() string {
	return "le destinataire n'a pas rendu le fichier d'état dans le délai de démarrage"
}
