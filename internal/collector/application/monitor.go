package application

import (
	"log/slog"
	"sync"
	"time"
)

// monitor surveille ce qui attend l'acquittement de l'opérateur. Une alerte est une ligne du journal du sidecar, que la
// pile d'observabilité collecte même pendant une coupure ; elle n'est pas un message du run. Chaque alerte part une fois
// par franchissement de son seuil.
type monitor struct {
	mu       sync.Mutex
	run      string
	log      *slog.Logger
	brake    PodAgent // nil : la pause est journalisée, personne ne la reçoit
	disk     int64
	late     time.Duration
	veryLate time.Duration

	wasLate, wasVeryLate, wasHalf, paused bool
}

// crossed dit si le seuil vient d'être franchi, et retient où en est la mesure.
func crossed(over bool, was *bool) bool {
	fresh := over && !*was
	*was = over
	return fresh
}

// check compare le retard et l'occupation aux seuils : alertes de retard, alerte à 50 % du disque, pause à 90 %, relance
// sous 30 % après une pause.
func (m *monitor) check(now time.Time, b backlog) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var age time.Duration
	if b.Messages > 0 {
		age = now.Sub(b.Oldest)
	}
	state := []any{"run", m.run, "en_attente", b.Messages, "age", age.String(), "octets", b.Bytes, "limite", m.disk}
	if crossed(age >= m.late, &m.wasLate) {
		m.log.Warn("livraison en retard", append([]any{"alerte", "retard"}, state...)...)
	}
	if crossed(age >= m.veryLate, &m.wasVeryLate) {
		m.log.Error("livraison très en retard", append([]any{"alerte", "retard-long"}, state...)...)
	}
	if crossed(b.Bytes*2 >= m.disk, &m.wasHalf) {
		m.log.Warn("journal à moitié plein de messages non acquittés", append([]any{"alerte", "disque"}, state...)...)
	}
	switch {
	case !m.paused && b.Bytes*10 >= m.disk*9:
		m.paused = true
		m.log.Error("journal presque plein, awf est mis en pause", append([]any{"alerte", "pause"}, state...)...)
		if m.brake != nil {
			m.brake.Pause()
		}
	case m.paused && b.Bytes*10 < m.disk*3:
		m.paused = false
		m.log.Info("journal vidé, awf est relancé", state...)
		if m.brake != nil {
			m.brake.Resume()
		}
	}
}
