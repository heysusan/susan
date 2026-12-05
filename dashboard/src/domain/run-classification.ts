import type { Run } from './run';

/** Le filtre du tableau qui garde un run ; `null` : « Tous » seulement. */
export type RunFilter = 'request' | 'running' | 'failed' | 'done';
/** La carte de chiffres qui compte un run ; `null` : aucune. */
export type RunCard = RunFilter;

const DAY_MS = 24 * 3_600_000;

/** Le filtre d'un run, selon le tableau « Statut, carte et filtre » : la demande passe avant le statut. */
export function runFilter(run: Run): RunFilter | null {
  if (run.request) {
    return run.request.state === 'open' ? 'request' : null;
  }
  switch (run.status) {
    case 'pending':
    case 'running':
      return 'running';
    case 'completed':
      return 'done';
    case 'failed':
    case 'lost':
      return 'failed';
    case 'cancelled':
    case 'unknown':
      return null;
  }
}

/** La carte d'un run : « En échec » et « Terminés » ne comptent que les runs démarrés dans `]now - 24 h, now]`. */
export function runCard(run: Run, now: Date): RunCard | null {
  const filter = runFilter(run);
  if (filter !== 'failed' && filter !== 'done') {
    return filter;
  }
  const age = now.getTime() - run.startedAt.getTime();
  return age >= 0 && age < DAY_MS ? filter : null;
}
