import { durationMs, type Run } from './run';

/** Pourquoi un run demande une décision : une étape en échec sur un run vivant, un run en échec ou perdu, un run anormalement long. */
export type TopicReason = 'step-failed' | 'failed' | 'lost' | 'slow';

export interface Topic {
  readonly run: Run;
  readonly reason: TopicReason;
  /** L'étape en échec, quand la source la donne. */
  readonly step: string | null;
}

const ORDER: Record<TopicReason, number> = { 'step-failed': 0, failed: 1, lost: 1, slow: 2 };
/** Un run est « lent » au-delà de ce multiple de la durée médiane de ses prédécesseurs terminés. */
const SLOW_FACTOR = 3;
/** Sans cet historique, la médiane ne veut rien dire : aucun signal plutôt qu'une fausse alerte. */
const MIN_HISTORY = 3;

const keyOf = (r: Run): string => `${r.project ?? ''}/${r.workflow}`;
const failedStep = (r: Run): string | null => r.steps.find((s) => s.status === 'failed')?.name ?? null;

function median(values: readonly number[]): number {
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.floor(sorted.length / 2)]!;
}

/**
 * Les runs qui demandent l'attention, le plus urgent d'abord, puis le plus récent.
 * Un échec s'efface quand un run plus récent du même workflow (et du même projet) a réussi.
 */
export function triage(runs: readonly Run[], now: Date): readonly Topic[] {
  const latest = new Map<string, Run>();
  const durations = new Map<string, number[]>();
  for (const r of runs) {
    const key = keyOf(r);
    const known = latest.get(key);
    if (known === undefined || r.startedAt > known.startedAt) {
      latest.set(key, r);
    }
    if (r.status === 'completed') {
      durations.set(key, [...(durations.get(key) ?? []), durationMs(r, now)]);
    }
  }
  const topics: Topic[] = [];
  for (const r of runs) {
    if (r.request != null) {
      continue; // le run attend une réponse, ou sa suite est le run repris : ce n'est pas un échec
    }
    const step = failedStep(r);
    const history = durations.get(keyOf(r)) ?? [];
    if (r.status === 'running' && step !== null) {
      topics.push({ run: r, reason: 'step-failed', step });
    } else if (r.status === 'failed' && latest.get(keyOf(r)) === r) {
      topics.push({ run: r, reason: 'failed', step });
    } else if (r.status === 'lost' && latest.get(keyOf(r)) === r) {
      topics.push({ run: r, reason: 'lost', step: null });
    } else if (r.status === 'running' && history.length >= MIN_HISTORY && durationMs(r, now) > SLOW_FACTOR * median(history)) {
      topics.push({ run: r, reason: 'slow', step: null });
    }
  }
  return topics.sort((a, b) => ORDER[a.reason] - ORDER[b.reason] || b.run.startedAt.getTime() - a.run.startedAt.getTime());
}
