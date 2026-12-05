package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Config règle le collecteur. Les valeurs nulles prennent les défauts cités.
type Config struct {
	RunID          string
	Token          string // jeton court du run, transmis dans Hello
	Version        string
	HeartbeatEvery time.Duration // 10 s
	BackoffMin     time.Duration // 1 s
	BackoffMax     time.Duration // 30 s
	OutboxSize     int           // messages non acquittés gardés en mémoire, 1 000 ; le reste se relit du journal
	OutboxBytes    int           // octets de ces messages, 50 Mo
	DiskLimit      int64         // limite du journal, 500 Mo : alerte à 50 %, pause à 90 %, relance sous 30 %
	LateAfter      time.Duration // âge du plus ancien message non acquitté qui déclenche l'alerte de retard, 5 min
	VeryLateAfter  time.Duration // âge de la seconde alerte, plus grave, 15 min
	WatchEvery     time.Duration // période de la mesure du retard, 5 s
	Now            func() time.Time
	Sleep          func(time.Duration)
	Logger         *slog.Logger
	PodAgent       PodAgent    // reçoit la pause, la relance et l'annulation pour nexus-agent ; nil : elles sont seulement journalisées
	StateFiles     StateReader // lit à l'envoi le fichier d'état qu'une référence du journal désigne ; nil : aucun n'est envoyé
}

// Collector est la passerelle du pod vers l'opérateur : il prend les messages de nexus-agent et de nexus-plugin, les écrit
// à son journal, et les relaie sur un seul flux qui survit aux coupures. Il ne lance ni n'arrête aucun processus du run.
type Collector struct {
	cfg    Config
	uplink Uplink
	out    *queue
	watch  *monitor

	intakeMu sync.Mutex
	lastOf   map[Emitter]uint64 // dernier numéro reçu de chaque émetteur du pod

	alive    atomic.Int64 // heure du dernier battement de nexus-agent, en nanosecondes
	draining atomic.Bool  // rattrapage : la liaison s'arrête dès que le journal est livré

	stateAsk chan chan stateAnswer // demandes du fichier d'état du run à reprendre, servies par la liaison
}

// New assemble le collecteur. Le journal garde les messages jusqu'à leur acquittement ; ce qu'il contient déjà est renvoyé.
func New(cfg Config, uplink Uplink, journal Journal) *Collector {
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
	if cfg.OutboxBytes <= 0 {
		cfg.OutboxBytes = 50 << 20
	}
	if cfg.DiskLimit <= 0 {
		cfg.DiskLimit = 500 << 20
	}
	if cfg.LateAfter <= 0 {
		cfg.LateAfter = 5 * time.Minute
	}
	if cfg.VeryLateAfter <= 0 {
		cfg.VeryLateAfter = 15 * time.Minute
	}
	if cfg.WatchEvery <= 0 {
		cfg.WatchEvery = 5 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = time.Sleep
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	c := &Collector{cfg: cfg, uplink: uplink, lastOf: map[Emitter]uint64{}, stateAsk: make(chan chan stateAnswer),
		out:   newQueue(journal, cfg.OutboxSize, cfg.OutboxBytes, cfg.DiskLimit, cfg.Now),
		watch: &monitor{run: cfg.RunID, log: cfg.Logger, brake: cfg.PodAgent, disk: cfg.DiskLimit, late: cfg.LateAfter, veryLate: cfg.VeryLateAfter}}
	c.recover(journal)
	return c
}

// Run relaie les messages jusqu'à la fin de ctx : le sidecar s'arrête après le conteneur principal. Il rend une erreur
// ConnectionRefused quand l'opérateur ne peut pas être joint de façon définitive.
func (c *Collector) Run(ctx context.Context) error {
	watching, stop := context.WithCancel(ctx)
	defer stop()
	go func() { // le retard grandit sans qu'aucun message n'arrive : il se mesure aussi à intervalle fixe
		tick := time.NewTicker(c.cfg.WatchEvery)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				c.observe()
			case <-watching.Done():
				return
			}
		}
	}()
	err := c.link(ctx)
	var refused *ConnectionRefused
	if errors.As(err, &refused) {
		return err
	}
	<-ctx.Done() // le résultat est livré : le collecteur reste pour répondre à nexus-agent sur la socket
	return nil
}

// Drain livre le journal d'un pod terminé, sans nexus-agent ni awf : il envoie ce qui suit le dernier numéro acquitté et
// rend nil quand l'opérateur a tout acquitté. Un journal déjà livré n'ouvre aucune connexion. Il rend DrainTimedOut quand
// ctx se termine avant la livraison ; le journal garde alors tout ce qui n'est pas acquitté. Dans ce mode, le collecteur
// n'envoie pas de battement : personne ne lui signale que le run vit.
func (c *Collector) Drain(ctx context.Context) error {
	if c.Delivered() {
		return nil
	}
	c.draining.Store(true)
	err := c.link(ctx)
	var refused *ConnectionRefused
	if err == nil || errors.As(err, &refused) {
		return err
	}
	return &DrainTimedOut{Pending: c.out.backlog().Messages, Cause: err}
}

type stateAnswer struct {
	content []byte
	err     error
}

// Fetch demande à l'opérateur le fichier d'état du run à reprendre, pour nexus-agent. Il attend la liaison quand elle est
// coupée, jusqu'à la fin de ctx. Il rend StateMissing quand l'opérateur n'a pas de fichier utilisable.
func (c *Collector) Fetch(ctx context.Context) ([]byte, error) {
	answer := make(chan stateAnswer, 1)
	select {
	case c.stateAsk <- answer:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case got := <-answer:
		return got.content, got.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// observe compare ce qui attend l'acquittement aux seuils de retard et d'occupation du disque.
func (c *Collector) observe() { c.watch.check(c.cfg.Now(), c.out.backlog()) }

// Alive note que nexus-agent signale que le run vit : le collecteur envoie son battement tant que ce signal est récent.
func (c *Collector) Alive() { c.alive.Store(c.cfg.Now().UnixNano()) }

// beating dit si nexus-agent a signalé le run vivant depuis moins de trois intervalles de battement.
func (c *Collector) beating() bool {
	last := c.alive.Load()
	return last != 0 && c.cfg.Now().Sub(time.Unix(0, last)) <= 3*c.cfg.HeartbeatEvery
}

// link tient la connexion : il se reconnecte avec une attente croissante et rend nil une fois le résultat du run livré.
func (c *Collector) link(ctx context.Context) error {
	backoff := c.cfg.BackoffMin
	for {
		session, err := c.uplink.Connect(ctx)
		if err != nil {
			var cert *CertificateError
			if errors.As(err, &cert) {
				c.cfg.Logger.Error("certificat de l'opérateur refusé, les messages restent au journal", "cause", err)
				return &ConnectionRefused{Cause: err}
			}
			c.cfg.Logger.Warn("connexion impossible", "cause", err)
		} else {
			backoff = c.cfg.BackoffMin
			err = c.serve(ctx, session)
			_ = session.Close() // la session est finie dans tous les cas
			if err == nil {
				return nil
			}
			c.cfg.Logger.Warn("connexion perdue", "cause", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.cfg.Sleep(backoff)
		if backoff *= 2; backoff > c.cfg.BackoffMax {
			backoff = c.cfg.BackoffMax
		}
	}
}

// serve parle sur une session : Hello, messages non acquittés dans l'ordre, battements, acquittements, annulation et
// demandes de renvoi. Il rend nil quand l'opérateur a fermé le flux après le résultat du run : c'est sa confirmation.
func (c *Collector) serve(ctx context.Context, s Session) error {
	if err := s.Send(Outbound{Hello: &Hello{RunID: c.cfg.RunID, Token: c.cfg.Token, AgentVersion: c.cfg.Version, ResumeAfterSeq: c.out.lastAcked()}}); err != nil {
		return err
	}
	inbound := make(chan error, 1)
	resend := make(chan uint64, 1)
	states := make(chan *RestoredState, 1)
	var asking chan stateAnswer // demande de fichier d'état en attente de sa réponse sur ce flux
	defer func() {
		if asking != nil {
			asking <- stateAnswer{err: &FlowLost{}}
		}
	}()
	go func() {
		for {
			in, err := s.Receive()
			if err != nil {
				inbound <- err
				return
			}
			if in.Ack != nil {
				if err := c.out.ack(*in.Ack); err != nil {
					c.cfg.Logger.Warn("segment acquitté non supprimé du journal", "cause", err)
				}
				c.observe()
			}
			if in.Cancel {
				if c.cfg.PodAgent == nil {
					c.cfg.Logger.Warn("annulation reçue de l'opérateur, aucun lien vers nexus-agent")
				} else {
					c.cfg.PodAgent.Cancel() // nexus-agent arrête awf et remet le résultat annulé
				}
			}
			if in.State != nil {
				select {
				case states <- in.State:
				default: // personne n'attend plus ce fichier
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
	beat := time.NewTicker(c.cfg.HeartbeatEvery)
	defer beat.Stop()
	sent := c.out.lastAcked()
	var result uint64 // numéro du résultat du run, une fois envoyé
	for {
		pending, err := c.out.after(sent)
		if err != nil {
			return err
		}
		for _, entry := range pending {
			m := entry.Message
			if m.Relayed != nil { // le numéro d'un message relayé est sa place dans le journal
				r := *m.Relayed
				r.Seq = entry.Seq
				m.Relayed = &r
				if r.Result {
					result = entry.Seq
				}
				if r.State != nil { // le journal ne garde que la référence : le fichier se lit maintenant
					m = Outbound{State: c.upload(r)}
				}
			}
			if err := s.Send(m); err != nil {
				return err
			}
			sent = entry.Seq
		}
		if c.draining.Load() && c.Delivered() {
			return nil
		}
		select {
		case <-c.out.wake:
		case ask := <-c.stateAsk:
			if asking != nil {
				asking <- stateAnswer{err: &FlowLost{}} // une demande plus récente la remplace
			}
			asking = ask
			if err := s.Send(Outbound{StateQuery: true}); err != nil {
				return err
			}
		case state := <-states:
			if asking != nil {
				if state.Valid {
					asking <- stateAnswer{content: state.Content}
				} else {
					asking <- stateAnswer{err: &StateMissing{}}
				}
				asking = nil
			}
		case after := <-resend:
			// L'opérateur a reçu un numéro en avance : l'envoi reprend après le dernier qu'il détient. Ce que le journal
			// ne contient plus se déclare perdu.
			if lost := c.out.rewind(after); lost != nil {
				c.cfg.Logger.Warn("messages demandés par l'opérateur absents du journal, déclarés perdus", "premier", lost.First, "dernier", lost.Last)
				if err := s.Send(Outbound{Lost: lost}); err != nil {
					return err
				}
			}
			sent = c.out.lastAcked()
		case now := <-beat.C:
			if c.beating() {
				if err := s.Send(Outbound{Heartbeat: &now}); err != nil {
					return err
				}
			}
		case err := <-inbound:
			if asking != nil { // l'opérateur ferme le flux quand il n'a pas le fichier demandé
				var missing *StateMissing
				if !errors.As(err, &missing) {
					err = &FlowLost{Cause: err}
				}
				asking <- stateAnswer{err: err}
				asking = nil
				return err
			}
			if result > 0 && errors.Is(err, io.EOF) {
				// L'opérateur ferme le flux une fois le résultat appliqué : tout ce qui précède est livré.
				if err := c.out.ack(result); err != nil {
					c.cfg.Logger.Warn("segment acquitté non supprimé du journal", "cause", err)
				}
				return nil
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
