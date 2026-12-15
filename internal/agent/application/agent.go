package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
)

// Config règle l'agent. Les valeurs nulles prennent les défauts cités.
type Config struct {
	RunID          string
	Token          string // jeton court du run, transmis dans Hello
	Version        string
	AwfVersion     string
	HeartbeatEvery time.Duration     // 10 s
	BackoffMin     time.Duration     // 1 s
	BackoffMax     time.Duration     // 30 s
	OutboxSize     int               // messages non acquittés gardés en mémoire, 1 000
	KillAfter      time.Duration     // délai entre l'arrêt demandé et l'arrêt forcé d'awf, 30 s
	DeliveryWait   time.Duration     // délai de livraison : attente, après la fin d'awf, de la confirmation que l'opérateur a tout acquitté, 30 s
	StartWait      time.Duration     // délai de démarrage : attente du destinataire avant de lancer awf, 30 s
	DrainAfterExit time.Duration     // attente des derniers événements du fichier d'état après la fin d'awf, 0 : aucune
	PluginMarker   string            // fichier que le plugin crée en démarrant ; vide : le chargement n'est pas contrôlé
	PluginWait     time.Duration     // attente de ce témoin après le lancement d'awf, 10 s
	ResumeFrom     string            // étape de reprise d'un run suspendu ; vide : `awf run`
	States         StateStore        // restaure le fichier d'état du run à reprendre ; requis avec ResumeFrom
	AnswerInputs   AnswerInputReader // nomme l'input de la réponse à la reprise ; nil : aucun input nommé
	Suspension     Suspension        // lit le fichier d'état d'un run suspendu ; nil : aucun fichier n'est remis
	Push           Pusher            // pousse la branche du clone à la fin d'awf ; nil : run sans dépôt, rien n'est poussé
	Secrets        []string          // valeurs masquées dans la sortie d'une étape en échec (jeton du run, clé du modèle, entrées)
	Evidence       Evidence          // ce que le pod d'un run en échec perdra avec lui (rapports d'awf, message du modèle) ; nil : rien
	Sleep          func(time.Duration)
	Logger         *slog.Logger
}

// Agent mène un run : il lance awf, remet son résultat au destinataire et rend ce résultat, dont le conteneur tire son
// code de sortie.
type Agent struct {
	cfg       Config
	launcher  Launcher
	recipient Recipient
	events    <-chan domain.StepEvent
	out       *outbox

	process   Process
	cancelOne sync.Once
	cancelled atomic.Bool
	over      atomic.Bool // awf est terminé : plus de battement, sauf pendant le push
	pushing   atomic.Bool // le push de fin de run est en cours : les battements continuent
}

// New assemble l'agent. events porte les changements d'étape lus dans le fichier d'état d'awf ; nil quand rien ne le lit.
func New(cfg Config, launcher Launcher, recipient Recipient, events <-chan domain.StepEvent) *Agent {
	if cfg.HeartbeatEvery <= 0 {
		cfg.HeartbeatEvery = 10 * time.Second
	}
	if cfg.BackoffMin <= 0 {
		cfg.BackoffMin = time.Second
	}
	if cfg.BackoffMax < cfg.BackoffMin {
		cfg.BackoffMax = 30 * time.Second
	}
	if cfg.OutboxSize <= 0 {
		cfg.OutboxSize = 1000
	}
	if cfg.KillAfter <= 0 {
		cfg.KillAfter = 30 * time.Second
	}
	if cfg.DeliveryWait <= 0 {
		cfg.DeliveryWait = 30 * time.Second
	}
	if cfg.PluginWait <= 0 {
		cfg.PluginWait = 10 * time.Second
	}
	if cfg.StartWait <= 0 {
		cfg.StartWait = 30 * time.Second
	}
	if cfg.Sleep == nil {
		cfg.Sleep = time.Sleep
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Agent{cfg: cfg, launcher: launcher, recipient: recipient, events: events, out: newOutbox(cfg.OutboxSize)}
}

// Run attend le destinataire, lance awf et rend son résultat. Il rend RecipientAbsent quand le destinataire ne répond pas
// pendant le délai de démarrage (awf n'est pas lancé), LaunchFailed quand awf ne démarre pas, et RecipientRefused quand
// le destinataire ne peut pas être joint de façon définitive : awf est alors arrêté, puisque rien ne peut être rapporté.
func (a *Agent) Run(ctx context.Context) (domain.Result, error) {
	first, err := a.await(ctx)
	if err != nil {
		return domain.Result{ExitCode: -1}, err
	}
	var resume *Resumption
	if a.cfg.ResumeFrom != "" {
		execution, input, err := a.restore(ctx, first)
		first = nil // le flux de la restauration est fermé
		if err != nil {
			// awf n'est pas lancé : le destinataire reçoit un échec dont le code nomme la restauration.
			a.cfg.Logger.Error("le fichier d'état du run à reprendre n'a pas pu être restauré, awf n'est pas lancé", "cause", err)
			failed := domain.Result{ExitCode: ExitRestore}
			a.out.add(Message{Result: &failed})
			a.deliver(ctx)
			return failed, &RestoreFailed{Cause: err}
		}
		resume = &Resumption{Execution: execution, From: a.cfg.ResumeFrom, AnswerInput: input}
	}
	process, err := a.launcher.Start(ctx, resume)
	if err != nil {
		if first != nil {
			_ = first.Close() // rien n'a été envoyé sur ce flux
		}
		return domain.Result{ExitCode: -1}, &LaunchFailed{Cause: err}
	}
	a.process = process
	go a.checkPlugin(ctx)
	if a.events != nil {
		go func() {
			for e := range a.events {
				a.report(e)
			}
		}()
	}
	waited := make(chan domain.Result, 1)
	go func() { waited <- process.Wait() }()

	linkCtx, stop := context.WithCancel(ctx)
	defer stop()
	delivered := make(chan error, 1)
	go func() { delivered <- a.link(linkCtx, first) }()

	var res domain.Result
	select {
	case res = <-waited:
	case err := <-delivered:
		a.terminate()
		return <-waited, err
	}
	a.over.Store(true)
	// Le fichier d'état porte encore la fin du run : ses derniers événements passent avant le résultat, que le plugin les
	// ait remis ou non.
	time.Sleep(a.cfg.DrainAfterExit)
	res.Cancelled = a.cancelled.Load()
	suspended := false
	if !res.Cancelled {
		suspended = a.reportSuspension()
	}
	if !res.Succeeded() && !res.Cancelled && !suspended { // awf sort en échec sur l'état de suspension : le run attend, il n'a pas échoué
		a.reportEvidence()
	}
	if a.cfg.Push != nil {
		// Le push précède le résultat : un push refusé fait échouer le run, et le résultat dit ce qui a été poussé.
		a.pushing.Store(true)
		push := a.cfg.Push.Push(ctx)
		a.pushing.Store(false)
		res.Push = &push
	}
	a.out.add(Message{Result: &res})

	select {
	case err := <-delivered:
		if err != nil {
			a.cfg.Logger.Warn("résultat non remis au destinataire", "cause", err)
		}
	case <-time.After(a.cfg.DeliveryWait):
		// Le pod n'est pas retenu plus longtemps : avec un collecteur, ce qui n'est pas livré reste dans son journal.
		a.cfg.Logger.Warn("livraison non confirmée dans le délai, nexus-agent sort avec le code du run",
			"attente", a.cfg.DeliveryWait.String(), "non_acquittes_par_le_destinataire", len(a.out.after(a.out.lastAcked())))
	}
	return res, nil
}

// ExitRestore est le code de sortie d'un run que nexus-agent n'a pas lancé parce que le fichier d'état à reprendre n'a pas
// pu être restauré. C'est aussi le code du résultat remis au destinataire.
const ExitRestore = 73

// restore demande au destinataire le fichier d'état du run à reprendre, sur le flux que await a ouvert, et le restaure
// dans le stockage d'awf. Il ferme ce flux et rend l'identifiant d'exécution du fichier et l'input que nomme sa dernière
// demande (vide sans AnswerInputs).
func (a *Agent) restore(ctx context.Context, s Session) (string, string, error) {
	defer s.Close() //nolint:errcheck // le flux ne sert qu'à cette demande
	if err := s.Send(Message{Hello: &Hello{RunID: a.cfg.RunID, Token: a.cfg.Token, AgentVersion: a.cfg.Version, AwfVersion: a.cfg.AwfVersion}}); err != nil {
		return "", "", err
	}
	if err := s.Send(Message{StateQuery: true}); err != nil {
		return "", "", err
	}
	type answer struct {
		state *RestoredState
		err   error
	}
	got := make(chan answer, 1)
	go func() {
		for {
			in, err := s.Receive()
			if err != nil || in.State != nil {
				got <- answer{in.State, err}
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return "", "", ctx.Err()
	case <-time.After(a.cfg.StartWait):
		return "", "", &StateTimedOut{}
	case ans := <-got:
		if ans.err != nil {
			return "", "", ans.err
		}
		if !ans.state.Valid {
			return "", "", &StateInvalid{}
		}
		execution, err := a.cfg.States.Restore(ans.state.Content)
		if err != nil || a.cfg.AnswerInputs == nil {
			return execution, "", err
		}
		input, err := a.cfg.AnswerInputs.AnswerInput(ans.state.Content)
		if err != nil {
			return "", "", err
		}
		return execution, input, nil
	}
}

// deliver remet ce que la file contient sans awf : il tient le flux jusqu'à l'accusé du résultat, au plus DeliveryWait.
func (a *Agent) deliver(ctx context.Context) {
	linkCtx, stop := context.WithTimeout(ctx, a.cfg.DeliveryWait)
	defer stop()
	if err := a.link(linkCtx, nil); err != nil {
		a.cfg.Logger.Warn("résultat non remis au destinataire", "cause", err)
	}
}

// reportSuspension remet le fichier d'état quand le run s'est arrêté sur l'état de suspension, avant le résultat : la
// réponse à la demande ne peut pas arriver avant le fichier. Un échec est journalisé en erreur, car la reprise attend ce
// fichier. Il dit si le run s'est arrêté sur l'état de suspension.
func (a *Agent) reportSuspension() bool {
	if a.cfg.Suspension == nil {
		return false
	}
	file, suspended, err := a.cfg.Suspension.Capture()
	if err != nil {
		a.cfg.Logger.Error("fichier d'état illisible, la reprise du run n'aura pas son état", "cause", err)
		return false
	}
	if suspended {
		a.out.add(Message{State: &file})
	}
	return suspended
}

// EvidenceStep est le nom de l'étape, absente du workflow, qui porte la preuve d'un run en échec. Sans « / » : le plan de
// contrôle lirait un préfixe de sous-workflow.
const EvidenceStep = "nexus-evidence"

// reportEvidence remet, comme sortie d'une étape en échec, ce que le run laisse dans le pod : awf n'enregistre pas la
// sortie d'une étape d'agent qui échoue, et ses rapports disparaissent avec le pod. La sortie passe par FailureOutput,
// bornée et masquée.
func (a *Agent) reportEvidence() {
	if a.cfg.Evidence == nil {
		return
	}
	text := a.cfg.Evidence.Collect()
	if text == "" {
		return
	}
	now := time.Now().UTC()
	a.report(domain.StepEvent{Step: EvidenceStep, Status: domain.StepFailed, StartedAt: now, CompletedAt: now, Stdout: text})
}

// report remet un changement d'étape lu dans le fichier d'état, puis la demande que le workflow a écrite sur la sortie de
// l'étape qui vient de finir. Le plan de contrôle dédoublonne l'un et l'autre avec ce que le plugin a déjà remis.
func (a *Agent) report(e domain.StepEvent) {
	request, malformed := e.Request, e.RequestErr
	e.Request, e.RequestErr = nil, nil // la demande part dans son propre message
	if e.Stdout != "" || e.Stderr != "" {
		e.FailureOutput = domain.FailureOutput(e.Stdout, e.Stderr, a.cfg.Secrets)
	}
	e.Stdout, e.Stderr = "", "" // la sortie brute ne part jamais
	a.out.add(Message{Event: &e})
	switch {
	case malformed != nil:
		a.cfg.Logger.Warn("demande illisible sur la sortie d'une étape, elle n'est pas remise", "step", e.Step, "cause", malformed)
	case request != nil:
		a.out.add(Message{Request: request})
	}
}

// checkPlugin attend le témoin que le plugin crée en démarrant. AWF le dit chargé même quand son processus ne peut pas
// démarrer, et poursuit le run sans erreur : sans témoin dans le délai, l'agent le signale au destinataire et le run
// continue avec les seuls événements du fichier d'état.
func (a *Agent) checkPlugin(ctx context.Context) {
	if a.cfg.PluginMarker == "" {
		return
	}
	deadline := time.Now().Add(a.cfg.PluginWait)
	for {
		if _, err := os.Stat(a.cfg.PluginMarker); err == nil {
			return
		}
		if time.Now().After(deadline) || a.over.Load() {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	a.cfg.Logger.Warn("nexus-plugin n'a pas démarré, le run continue avec les événements du fichier d'état")
	a.out.add(Message{PluginAbsent: true})
}

func (a *Agent) terminate() { a.cancelOne.Do(func() { go a.process.Terminate(a.cfg.KillAfter) }) }

// await ouvre le premier flux vers le destinataire, en réessayant pendant le délai de démarrage.
func (a *Agent) await(ctx context.Context) (Session, error) {
	deadline := time.Now().Add(a.cfg.StartWait)
	backoff := a.cfg.BackoffMin
	for {
		session, err := a.recipient.Connect(ctx)
		if err == nil {
			return session, nil
		}
		var refused *RecipientRefused
		if errors.As(err, &refused) {
			return nil, err
		}
		if ctx.Err() != nil || !time.Now().Add(backoff).Before(deadline) {
			a.cfg.Logger.Error("le destinataire ne répond pas, awf n'est pas lancé", "attente", a.cfg.StartWait.String(), "cause", err)
			return nil, &RecipientAbsent{Cause: err}
		}
		a.cfg.Sleep(backoff)
		if backoff *= 2; backoff > a.cfg.BackoffMax {
			backoff = a.cfg.BackoffMax
		}
	}
}

// link tient le flux, à partir de celui que await a ouvert : il se reconnecte avec une attente croissante et rend nil une
// fois le résultat acquitté.
func (a *Agent) link(ctx context.Context, session Session) error {
	backoff := a.cfg.BackoffMin
	for {
		var err error
		if session == nil {
			session, err = a.recipient.Connect(ctx)
		}
		if err != nil {
			var refused *RecipientRefused
			if errors.As(err, &refused) {
				a.cfg.Logger.Error("destinataire injoignable de façon définitive", "cause", err)
				return err
			}
			a.cfg.Logger.Warn("connexion au destinataire impossible", "cause", err)
		} else {
			backoff = a.cfg.BackoffMin
			err = a.serve(ctx, session)
			_ = session.Close() // le flux est fini dans tous les cas
			session = nil
			if err == nil {
				return nil
			}
			a.cfg.Logger.Warn("flux vers le destinataire perdu", "cause", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.cfg.Sleep(backoff)
		if backoff *= 2; backoff > a.cfg.BackoffMax {
			backoff = a.cfg.BackoffMax
		}
	}
}

// serve parle sur un flux : Hello, messages non acquittés dans l'ordre, battements tant qu'awf tourne, acquittements,
// demandes de renvoi et annulation. Il rend nil quand le destinataire confirme que l'opérateur a tout acquitté,
// résultat compris.
func (a *Agent) serve(ctx context.Context, s Session) error {
	if err := s.Send(Message{Hello: &Hello{RunID: a.cfg.RunID, Token: a.cfg.Token, AgentVersion: a.cfg.Version, AwfVersion: a.cfg.AwfVersion, ResumeAfterSeq: a.out.lastAcked()}}); err != nil {
		return err
	}
	inbound := make(chan error, 1)
	resend := make(chan uint64, 1)
	delivered := make(chan struct{}, 1)
	go func() {
		for {
			in, err := s.Receive()
			if err != nil {
				inbound <- err
				return
			}
			if in.Ack != nil {
				a.out.ack(*in.Ack)
			}
			if in.Cancel {
				a.cancelled.Store(true)
				a.terminate()
			}
			if in.Delivered != nil && *in.Delivered {
				select {
				case delivered <- struct{}{}:
				default:
				}
			}
			// La pause ne fait pas échouer le run : awf et ses enfants sont figés, aucune étape ne démarre, puis ils
			// reprennent là où ils s'étaient arrêtés.
			if in.Pause && !a.over.Load() {
				if err := a.process.Suspend(); err != nil {
					a.cfg.Logger.Error("awf n'a pas pu être mis en pause", "cause", err)
				} else {
					a.cfg.Logger.Warn("awf est en pause : le journal de nexus-collector est presque plein")
				}
			}
			if in.Resume && !a.over.Load() {
				if err := a.process.Continue(); err != nil {
					a.cfg.Logger.Error("awf n'a pas pu être relancé après la pause", "cause", err)
				} else {
					a.cfg.Logger.Info("awf est relancé : le journal de nexus-collector s'est vidé")
				}
			}
			if in.Resend != nil {
				select { // la dernière demande remplace celle que la boucle d'envoi n'a pas encore lue
				case <-resend:
				default:
				}
				resend <- *in.Resend
			}
		}
	}()
	beat := time.NewTicker(a.cfg.HeartbeatEvery)
	defer beat.Stop()
	sent := a.out.lastAcked()
	var result uint64 // numéro du résultat du run, une fois envoyé
	asked := false    // la confirmation de livraison est demandée sur ce flux
	for {
		pending := a.out.after(sent)
		if len(pending) > 0 && pending[0].Seq > sent+1 {
			// La file a abandonné les messages qui précèdent : la perte se déclare, le destinataire l'enregistre et
			// reprend au numéro suivant au lieu d'attendre un trou qui ne se comblera pas.
			lost := LostRange{First: sent + 1, Last: pending[0].Seq - 1}
			a.cfg.Logger.Warn("messages abandonnés par la file, déclarés perdus", "premier", lost.First, "dernier", lost.Last)
			if err := s.Send(Message{Lost: &lost}); err != nil {
				return err
			}
		}
		for _, m := range pending {
			if err := s.Send(m); err != nil {
				return err
			}
			sent = m.Seq
			if m.Result != nil {
				result = m.Seq
			}
		}
		if result > 0 && a.out.lastAcked() >= result && !asked {
			// Le destinataire détient le résultat. Reste à savoir si l'opérateur l'a : nexus-collector le dit quand son
			// journal est livré, nexus-operator tout de suite.
			asked = true
			if err := s.Send(Message{DeliveryQuery: true}); err != nil {
				return err
			}
		}
		select {
		case <-delivered:
			return nil
		case <-a.out.wake:
		case after := <-resend:
			sent = after
		case now := <-beat.C:
			if !a.over.Load() || a.pushing.Load() {
				if err := s.Send(Message{Heartbeat: &now}); err != nil {
					return err
				}
			}
		case err := <-inbound:
			if result > 0 && errors.Is(err, io.EOF) {
				return nil // l'opérateur ferme le flux une fois le résultat appliqué : c'est sa confirmation
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
