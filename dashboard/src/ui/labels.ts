import type { ItemStatus } from '../domain/backlog';
import type { CapState } from '../domain/budget';
import type { BoardAction, Column } from '../domain/board';
import type { ReviewSeverity } from '../domain/review';
import type { Run, RunRequest, RunStatus, StepStatus } from '../domain/run';
import type { LoadFailure } from '../application/usecases';
import { ACCEPT_ICON, ARCHIVE_ICON, CONVERSATION_ICON, DRAFT_ICON, LAUNCH_ICON, PULL_REQUEST_ICON, READY_ICON, REVIEW_ICON, REVISE_ICON, SYNC_ICON } from './positronic/icons';

/** Le glyphe double la couleur : un statut ne repose jamais sur la couleur seule. */
export const STATUS: Record<RunStatus | StepStatus, { glyph: string; label: string }> = {
  pending: { glyph: '○', label: 'En attente' },
  running: { glyph: '▶', label: 'En cours' },
  completed: { glyph: '✓', label: 'Terminé' },
  failed: { glyph: '✕', label: 'En échec' },
  cancelled: { glyph: '–', label: 'Annulé' },
  lost: { glyph: '?', label: 'Perdu' },
  unknown: { glyph: '~', label: 'Issue inconnue' },
};

/** Un run qui a posé une question s'affiche par l'état de sa demande, jamais comme un échec. */
export const REQUEST_STATUS: Record<RunRequest['state'], { glyph: string; label: string }> = {
  open: { glyph: '⏸', label: 'En attente de votre réponse' },
  answered: { glyph: '↪', label: 'Question répondue' },
};

/**
 * Le statut d'un élément du backlog. U+FE0E force la présentation texte de ▶ et ⏸,
 * que certains systèmes affichent sinon en emoji coloré.
 */
export const ITEM_STATUS: Record<ItemStatus, { glyph: string; label: string }> = {
  backlog: { glyph: '○', label: 'Idée' },
  ready: { glyph: '●', label: 'Prêt' },
  'in-progress': { glyph: '▶︎', label: 'En cours' },
  'awaiting-answer': { glyph: '⏸︎', label: 'En attente de votre réponse' },
  'in-review': { glyph: '◎', label: 'En revue' },
  done: { glyph: '✓', label: 'Terminé' },
};

/** Les colonnes du tableau, dans l'ordre de `COLUMNS`. U+FE0E force la présentation texte de ▶ et ⏸. */
export const COLUMN: Record<Column, { glyph: string; label: string }> = {
  idea: { glyph: '○', label: 'Idée' },
  design: { glyph: '◐', label: 'Conception' },
  ready: { glyph: '●', label: 'Prêt' },
  'in-progress': { glyph: '▶︎', label: 'En cours' },
  'awaiting-answer': { glyph: '⏸︎', label: 'Réponse attendue' },
  'in-review': { glyph: '◎', label: 'En relecture' },
  done: { glyph: '✓', label: 'Fait' },
};

/** Le libellé des actions d'une carte qui lancent un workflow, et de « Prêt ». */
export const ACTION: Record<Exclude<BoardAction, 'answer' | 'merge'>, string> = {
  draft: 'Rédiger le change',
  review: 'Faire relire',
  accept: 'Accepter',
  revise: 'Traiter les remarques',
  apply: 'Tout réaliser',
  sync: 'Mettre à jour les spécifications',
  archive: 'Archiver',
  confirm: 'Prêt',
};

/** « Fusionner » starts the merge run of the branch of the card that waits for a merge. */
export const MERGE = 'Fusionner';

/** The icon of an action of the board, by action: the same action shows the same drawing on the board and in the backlog. */
export const ACTION_ICON: Record<BoardAction, string> = {
  draft: DRAFT_ICON,
  review: REVIEW_ICON,
  accept: ACCEPT_ICON,
  revise: REVISE_ICON,
  apply: LAUNCH_ICON,
  sync: SYNC_ICON,
  archive: ARCHIVE_ICON,
  confirm: READY_ICON,
  // ponytail: the pull request drawing until « Fusionner » gets its own icon.
  merge: PULL_REQUEST_ICON,
  answer: CONVERSATION_ICON,
};

/** « Répondre » ouvre la discussion de la carte : il ne lance aucun workflow. */
export const ANSWER = 'Répondre';

export const actionLabel = (action: BoardAction): string => (action === 'answer' ? ANSWER : action === 'merge' ? MERGE : ACTION[action]);

/** Le stade d'une carte du tableau, lu en texte. */
export const STAGE = {
  draft: 'Brouillon',
  'accepted-on-branch': 'Acceptation à fusionner',
  accepted: 'Accepté',
  'archive-to-merge': 'Archive à fusionner',
  'pull-request-to-open': 'Pull request à ouvrir',
  unknown: 'progression inconnue',
} as const;

/** Le marqueur d'un élément bloqué. */
export const BLOCKED: { glyph: string; label: string } = { glyph: '⊘', label: 'Bloqué' };

/** L'état d'un plafond du budget. U+FE0E force la présentation texte de ⚠. */
export const BUDGET_STATE: Record<CapState, { glyph: string; label: string }> = {
  ok: { glyph: '✓', label: 'Dans le budget' },
  warning: { glyph: '⚠︎', label: 'Attention' },
  exhausted: { glyph: '■', label: 'Plafond atteint' },
  unset: { glyph: '○', label: 'Aucun plafond' },
};

/** Le marqueur d'un élément arrêté parce que son projet a atteint un plafond. */
export const STOPPED_FOR_BUDGET: { glyph: string; label: string } = { glyph: '⊘', label: 'Arrêté pour budget' };

/** Le statut affiché d'un run et sa classe CSS : la demande du run passe avant son statut. */
export function runStatus(run: Run): { glyph: string; label: string; css: string } {
  if (run.request != null) {
    return { ...REQUEST_STATUS[run.request.state], css: run.request.state === 'open' ? 'status-waiting' : 'status-answered' };
  }
  const shown = STATUS[run.status];
  const label = run.status === 'cancelled' && run.cancelCause === 'budget' ? `${shown.label} · budget` : shown.label;
  return { glyph: shown.glyph, label, css: `status-${run.status}` };
}

/** Le lien vers la question d'une demande, dans la page « À traiter par vous ». Relatif, comme la navigation (shell.ts). */
export const questionHref = (request: RunRequest): string => `requests#${encodeURIComponent(request.id)}`;

/** La page d'un run. Relatif, comme la navigation : il vaut depuis `/` et depuis `/runs/<id>`, qui porte `<base href="../">`. */
export const runHref = (id: string): string => `runs/${encodeURIComponent(id)}`;

/** Ce qui s'est passé, pourquoi, quoi faire. `subject` complète « n'a pas pu être chargé(e) ». */
export function failureMessage(subject: string, reason: LoadFailure): { what: string; why: string; todo: string } {
  switch (reason) {
    case 'unreachable':
      return {
        what: `${subject} n'a pas pu être chargé.`,
        why: 'Le serveur du dashboard ne répond pas.',
        todo: 'Vérifiez que le dashboard est démarré et que votre connexion fonctionne, puis réessayez.',
      };
    case 'rejected':
      return {
        what: `${subject} n'a pas pu être chargé.`,
        why: 'Le serveur du dashboard a rencontré un problème en traitant la demande.',
        todo: 'Réessayez dans un instant. Si le problème continue, consultez les journaux du serveur.',
      };
    case 'not-found':
      return {
        what: `${subject} n'a pas été trouvé.`,
        why: "Ce run n'existe pas ou n'est plus dans l'historique d'AWF.",
        todo: 'Choisissez un autre run dans la liste.',
      };
  }
}

export const formatTime = (d: Date): string => d.toLocaleTimeString('fr-FR');

export function formatDuration(ms: number): string {
  const s = Math.round(ms / 1000);
  if (s < 60) {
    return `${s} s`;
  }
  const m = Math.floor(s / 60);
  return m < 60 ? `${m} min ${s % 60} s` : `${Math.floor(m / 60)} h ${m % 60} min`;
}

const RELATIVE = new Intl.RelativeTimeFormat('fr', { numeric: 'auto' });
const UNITS: readonly [Intl.RelativeTimeFormatUnit, number][] = [
  ['year', 365 * 86_400_000],
  ['month', 30 * 86_400_000],
  ['day', 86_400_000],
  ['hour', 3_600_000],
  ['minute', 60_000],
];

/** « il y a 3 heures », « hier », « maintenant » : how long before `now` the date is, in the largest unit that fits. */
export function formatRelative(date: Date, now: Date): string {
  const elapsed = now.getTime() - date.getTime();
  for (const [unit, ms] of UNITS) {
    if (Math.abs(elapsed) >= ms) {
      return RELATIVE.format(-Math.trunc(elapsed / ms), unit);
    }
  }
  return 'maintenant';
}

const REVIEW_STATUS: Record<string, string> = {
  clean: 'Aucun bloquant',
  waiting: 'En attente de votre décision',
  accepted: 'Accepté malgré les bloquants',
  revise: 'À réviser',
  abandoned: 'Abandonné',
};

/** The status of a review record, in words; a status it does not name reads as is. */
export function reviewStatusLabel(status: string): string {
  return REVIEW_STATUS[status] ?? `Statut ${status}`;
}

const SEVERITY: Record<ReviewSeverity, string> = { blocking: 'Bloquant', 'non-blocking': 'Non bloquant', nitpick: 'Détail' };

/** The severity of a review finding, in words; « Non classé » when neither its label nor its raw severity classifies it. */
export function severityLabel(severity: ReviewSeverity | null): string {
  return severity === null ? 'Non classé' : SEVERITY[severity];
}
