import type { Run } from './run';
import { runFilter } from './run-classification';

/** Une heure de la fenêtre glissante : l'heure locale de son début, les runs démarrés, ceux en échec. */
export interface HourSlot {
  readonly hour: number;
  readonly started: number;
  readonly failed: number;
}

const HOUR_MS = 3_600_000;
const SLOTS = 24;

/**
 * Les 24 intervalles d'une heure de `]now - 24 h, now]`, du plus ancien au plus récent.
 * Chaque intervalle est ouvert à gauche et fermé à droite ; un run en échec suit `runFilter`.
 */
export function hourlyActivity(runs: readonly Run[], now: Date): readonly HourSlot[] {
  const end = now.getTime();
  const slots = Array.from({ length: SLOTS }, (_, i) => ({
    hour: new Date(end - (SLOTS - i) * HOUR_MS).getHours(),
    started: 0,
    failed: 0,
  }));
  for (const run of runs) {
    const age = end - run.startedAt.getTime();
    if (age < 0 || age >= SLOTS * HOUR_MS) {
      continue;
    }
    // ponytail: age is in [0, 24 h), so the index is always within the 24 slots.
    const slot = slots[SLOTS - 1 - Math.floor(age / HOUR_MS)]!;
    slot.started += 1;
    if (runFilter(run) === 'failed') {
      slot.failed += 1;
    }
  }
  return slots;
}
