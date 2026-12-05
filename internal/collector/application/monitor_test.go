package application

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type recordingBrake struct{ calls []string }

func (b *recordingBrake) Pause()  { b.calls = append(b.calls, "pause") }
func (b *recordingBrake) Resume() { b.calls = append(b.calls, "resume") }
func (b *recordingBrake) Cancel() { b.calls = append(b.calls, "cancel") }

type watched struct {
	*monitor
	logs  bytes.Buffer
	brake recordingBrake
	now   time.Time
}

func newWatched() *watched {
	w := &watched{now: time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)}
	w.monitor = &monitor{run: "run-1", log: slog.New(slog.NewJSONHandler(&w.logs, nil)), brake: &w.brake, disk: 1000, late: 5 * time.Minute, veryLate: 15 * time.Minute}
	return w
}

// aged vérifie un arriéré de trois messages dont le plus ancien a cet âge.
func (w *watched) aged(age time.Duration) {
	w.check(w.now, backlog{Messages: 3, Bytes: 10, Oldest: w.now.Add(-age)})
}

// filled vérifie un arriéré récent qui occupe ce nombre d'octets, sur une limite de 1 000.
func (w *watched) filled(size int64) {
	w.check(w.now, backlog{Messages: 3, Bytes: size, Oldest: w.now})
}

// alerts rend les alertes émises depuis le dernier appel, par leur nom.
func (w *watched) alerts(t *testing.T) (out []string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(w.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("ligne de journal illisible : %s", line)
		}
		if name, ok := entry["alerte"].(string); ok {
			out = append(out, name)
		}
	}
	w.logs.Reset()
	return out
}

func same(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// Scénarios « Coupure de plus de cinq minutes » et « Coupure longue ».
func TestADeliveryLateByFiveThenFifteenMinutesRaisesEachAlertOnce(t *testing.T) {
	w := newWatched()
	w.aged(5*time.Minute - time.Second)
	if got := w.alerts(t); len(got) != 0 {
		t.Fatalf("alerte avant 5 minutes : %v", got)
	}
	w.aged(5 * time.Minute)
	if !strings.Contains(w.logs.String(), `"run":"run-1"`) || !strings.Contains(w.logs.String(), `"en_attente":3`) || !strings.Contains(w.logs.String(), `"age":"5m0s"`) {
		t.Errorf("l'alerte doit nommer le run, le nombre de messages en attente et l'âge du plus ancien : %s", w.logs.String())
	}
	if got := w.alerts(t); !same(got, []string{"retard"}) {
		t.Fatalf("à 5 minutes : %v", got)
	}
	w.aged(6 * time.Minute)
	w.aged(14 * time.Minute)
	if got := w.alerts(t); len(got) != 0 {
		t.Fatalf("alerte répétée entre 5 et 15 minutes : %v", got)
	}
	w.aged(15 * time.Minute)
	if !strings.Contains(w.logs.String(), `"level":"ERROR"`) {
		t.Errorf("l'alerte de retard long doit être plus grave : %s", w.logs.String())
	}
	if got := w.alerts(t); !same(got, []string{"retard-long"}) {
		t.Fatalf("à 15 minutes : %v", got)
	}
	w.aged(20 * time.Minute)
	if got := w.alerts(t); len(got) != 0 {
		t.Fatalf("alerte répétée après 15 minutes : %v", got)
	}
}

func TestALateAlertIsRaisedAgainAtTheNextCrossing(t *testing.T) {
	w := newWatched()
	w.aged(6 * time.Minute)
	w.check(w.now, backlog{}) // tout est acquitté
	w.aged(6 * time.Minute)
	if got := w.alerts(t); !same(got, []string{"retard", "retard"}) {
		t.Fatalf("alertes : %v", got)
	}
}

// Scénarios « Journal à moitié plein » et « Run long qui livre normalement ».
func TestHalfTheDiskRaisesOneAlertPerCrossing(t *testing.T) {
	w := newWatched()
	w.filled(499)
	if got := w.alerts(t); len(got) != 0 {
		t.Fatalf("alerte sous 50 %% : %v", got)
	}
	w.filled(500)
	if got := w.alerts(t); !same(got, []string{"disque"}) {
		t.Fatalf("à 50 %% : %v", got)
	}
	w.filled(700)
	if got := w.alerts(t); len(got) != 0 {
		t.Fatalf("alerte répétée au-dessus de 50 %% : %v", got)
	}
	w.filled(100)
	w.filled(600)
	if got := w.alerts(t); !same(got, []string{"disque"}) {
		t.Fatalf("au second franchissement : %v", got)
	}
	if len(w.brake.calls) != 0 {
		t.Errorf("pause demandée sous 90 %% : %v", w.brake.calls)
	}
}

// Scénarios « Seuil de pause », « Occupation redescendue à 50 % » et « Seuil de relance ».
func TestAwfIsPausedAtNinetyPercentAndResumedOnlyUnderThirty(t *testing.T) {
	w := newWatched()
	w.filled(899)
	if len(w.brake.calls) != 0 {
		t.Fatalf("pause avant 90 %% : %v", w.brake.calls)
	}
	w.filled(900)
	w.filled(950)
	if !same(w.brake.calls, []string{"pause"}) {
		t.Fatalf("à 90 %% : %v", w.brake.calls)
	}
	if got := w.alerts(t); !same(got, []string{"disque", "pause"}) {
		t.Fatalf("alertes à 90 %% : %v", got)
	}
	w.filled(500)
	w.filled(300)
	if !same(w.brake.calls, []string{"pause"}) {
		t.Fatalf("relance à 50 %% ou à 30 %% : %v", w.brake.calls)
	}
	w.filled(299)
	w.filled(100)
	if !same(w.brake.calls, []string{"pause", "resume"}) {
		t.Fatalf("sous 30 %% : %v", w.brake.calls)
	}
	w.filled(200)
	if !same(w.brake.calls, []string{"pause", "resume"}) {
		t.Fatalf("relance sans pause : %v", w.brake.calls)
	}
}

func TestWithoutABrakeThePauseIsStillLogged(t *testing.T) {
	w := newWatched()
	w.monitor.brake = nil
	w.filled(900)
	if got := w.alerts(t); !same(got, []string{"disque", "pause"}) {
		t.Fatalf("alertes : %v", got)
	}
}
