// nexus-collector est le sidecar du pod d'un run : il reçoit sur une socket Unix les messages de nexus-agent et de
// nexus-plugin, les écrit à son journal et les relaie à nexus-operator sur un flux gRPC en TLS mutuel. C'est la seule
// sortie du pod vers le plan de contrôle. Il ne lance ni n'arrête aucun processus du run.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/gplanchat/susan/internal/collector/application"
	"github.com/gplanchat/susan/internal/collector/infrastructure/grpcuplink"
	"github.com/gplanchat/susan/internal/collector/infrastructure/journal"
	"github.com/gplanchat/susan/internal/collector/infrastructure/podsocket"
	"github.com/gplanchat/susan/internal/collector/infrastructure/statefs"
)

const (
	exitUsage       = 64
	exitConnection  = 70
	exitTLSSettings = 72
	exitJournal     = 74 // le journal des messages n'a pas pu être ouvert
	exitSocket      = 75 // la socket du pod n'a pas pu être ouverte
	exitDrain       = 76 // le rattrapage n'a pas livré le journal dans sa durée maximale
)

var version = "dev"

func main() { os.Exit(run()) }

func run() int {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	settings, err := parse(os.Args[1:], osEnv)
	if err != nil {
		var usage *UsageError
		if errors.As(err, &usage) {
			log.Error("réglage invalide", "variable", usage.Variable) // jamais la valeur : le jeton reste hors des journaux
		}
		return exitUsage
	}
	tlsConfig, err := grpcuplink.LoadTLS(settings.CertFile, settings.KeyFile, settings.CAFile)
	if err != nil {
		log.Error("configuration TLS inutilisable", "cause", err)
		return exitTLSSettings
	}
	messages, err := journal.Open(settings.JournalDir)
	if err != nil {
		log.Error("le journal des messages n'a pas pu être ouvert", "cause", err)
		return exitJournal
	}
	defer func() {
		if err := messages.Close(); err != nil {
			log.Error("le journal des messages n'a pas pu être fermé", "cause", err)
		}
	}()
	if cut, truncated := messages.Truncated(); truncated {
		log.Warn("journal tronqué après un arrêt brutal, les enregistrements valides sont gardés", "segment", cut.Segment, "position", cut.Offset, "octets_ecartes", cut.Dropped)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	// Un fichier d'état reçu par morceaux est posé à côté du journal, sur le même volume.
	spool := filepath.Join(settings.JournalDir, "state")
	if settings.Drain {
		// Rattrapage : le pod d'origine est terminé. Ni socket ni battement, le journal part puis le processus sort.
		// ponytail: un fichier d'état que le pod d'origine gardait dans son volume d'état n'est plus lisible ici ;
		// l'opérateur reçoit l'écart à sa place. Seul un fichier reçu par morceaux, posé à côté du journal, repart.
		collector := application.New(application.Config{
			RunID: settings.RunID, Token: settings.Token, Version: version, Logger: log,
			StateFiles: statefs.Reader{Roots: []string{settings.StatesDir, spool}},
		}, grpcuplink.New(settings.Endpoint, tlsConfig), journal.Store{Journal: messages})
		limited, cancel := context.WithTimeout(ctx, settings.DrainMax)
		defer cancel()
		err := collector.Drain(limited)
		var refused *application.ConnectionRefused
		var late *application.DrainTimedOut
		switch {
		case errors.As(err, &refused):
			log.Error("le rattrapage ne peut pas joindre l'opérateur", "cause", err)
			return exitConnection
		case errors.As(err, &late):
			log.Error("le rattrapage n'a pas livré le journal dans sa durée maximale", "messages_restants", late.Pending, "cause", err)
			return exitDrain
		case err != nil:
			log.Error("le rattrapage a échoué", "cause", err)
			return exitDrain
		}
		log.Info("journal livré à l'opérateur")
		return 0
	}
	socket := podsocket.NewServer(settings.RunID, spool, log)
	collector := application.New(application.Config{
		RunID: settings.RunID, Token: settings.Token, Version: version, HeartbeatEvery: settings.Heartbeat, Logger: log,
		PodAgent: socket, StateFiles: statefs.Reader{Roots: []string{settings.StatesDir, spool}},
	}, grpcuplink.New(settings.Endpoint, tlsConfig), journal.Store{Journal: messages})
	socket.Bind(collector, collector) // le fichier d'état d'une reprise vient de l'opérateur, par le collecteur
	listener, err := podsocket.Listen(settings.Socket)
	if err != nil {
		log.Error("la socket du pod n'a pas pu être ouverte", "cause", err)
		return exitSocket
	}
	go func() {
		if err := socket.Serve(ctx, listener); err != nil {
			log.Error("le service de la socket du pod s'est arrêté", "cause", err)
		}
	}()

	if err := collector.Run(ctx); err != nil {
		log.Error("le collecteur s'arrête", "cause", err)
		return exitConnection
	}
	return 0
}
