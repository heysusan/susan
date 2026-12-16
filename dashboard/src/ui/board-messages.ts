import type { Estimate, PlanFailure } from '../application/board';
import type { OperatorRefusal } from '../application/errors';
import type { CancelOutcome } from '../application/run-control';
import type { BacklogItem, GateEvent, LastMerge } from '../domain/backlog';
import { WORKFLOW_OF, type ActionOffer, type BoardAction, type Column, type DisabledReason, type RunAction } from '../domain/board';
import { formatEuros, formatTokens } from '../domain/costs';
import { NO_LOCAL_WRITES, UNTYPED_NAME } from './backlog-messages';
import type { RunCause, RunProgress } from '../domain/kanban';
import { ACTION, actionLabel, STATUS } from './labels';

/** What brings a card into each column, shown when the column is empty. */
export const EMPTY_COLUMN: Record<Column, string> = {
  idea: "Une idée saisie sur la page Backlog apparaît ici tant qu'aucun change n'est rédigé pour elle.",
  design: 'Une idée apparaît ici dès que « Rédiger le change » lance la rédaction de son change.',
  ready: 'Un change accepté apparaît ici une fois que vous le confirmez avec « Prêt ».',
  'in-progress': 'Un change apparaît ici quand « Tout réaliser » lance son run.',
  'awaiting-answer': "Un change apparaît ici quand son run attend votre réponse à une question.",
  'in-review': 'Un change apparaît ici quand son run termine et attend votre relecture.',
  done: 'Un change apparaît ici une fois livré.',
};

const branch = (item: BacklogItem): string => `docs/propose-${item.change ?? ''}`;

const openTasks = (count: number): string => (count === 1 ? '1 tâche encore ouverte' : `${count} tâches encore ouvertes`);

/** The text next to a disabled action: what happened and what to do. */
export function disabledReason(reason: DisabledReason, offer: ActionOffer, item: BacklogItem): string {
  switch (reason) {
    case 'no-project':
      return `Cette idée n'a pas de projet : le run ne sait pas dans quel dépôt travailler. Attribuez-lui un projet ci-dessous, puis cliquez sur « ${actionLabel(offer.action)} ».`;
    case 'open-tasks':
      return `Le change a ${openTasks(offer.openTasks)} dans tasks.md. Terminez-les avec « Tout réaliser », puis cliquez sur « ${actionLabel(offer.action)} ».`;
    case 'no-tasks':
      return "Aucune tâche numérotée n'a été lue dans le tasks.md du change. Vérifiez que tasks.md existe sur la branche du change et que ses tâches sont numérotées.";
    case 'drafting-branch-left':
      return `La branche ${branch(item)} existe encore alors que l'acceptation est sur main. Si elle porte une mise à jour des spécifications, fusionnez-la sur la forge ; supprimez-la ensuite, puis cliquez de nouveau sur « ${actionLabel(offer.action)} ».`;
    case 'untyped-name':
      return UNTYPED_NAME;
    case 'local-writes':
      return NO_LOCAL_WRITES;
    case 'no-build-branch':
      return `La branche de build du change n'apparaît pas encore sur la forge : « ${actionLabel('merge')} » n'a pas de branche à fusionner. Rechargez la page dans un instant ; si la branche manque toujours, relancez l'application du change.`;
    case 'all-tasks-done': {
      const tasks = item.progress?.known === true ? item.progress.tasks : null;
      const count = tasks === null ? '' : ` (${tasks.done} / ${tasks.total})`;
      return `Toutes les tâches de tasks.md sont cochées${count} : « ${actionLabel('apply')} » n'aurait rien à réaliser, et la forge ne montre pas encore de branche de build à fusionner. Rechargez la page dans un instant.`;
    }
  }
}

const count = (n: number, word: string): string => `${n} ${word}${n > 1 ? 's' : ''}`;

/** The findings of the review record of a change, by severity. */
export function reviewLine(review: { readonly blocking: number; readonly nonBlocking: number; readonly nitpick: number }): string {
  return `Relecture : ${count(review.blocking, 'bloquant')} · ${count(review.nonBlocking, 'non bloquant')} · ${count(review.nitpick, 'détail')}`;
}

/** Why the progress of a card is unknown, and what to do. */
export function progressReason(reason: 'untracked-project' | 'forge-unavailable', item: BacklogItem): string {
  return reason === 'untracked-project'
    ? `L'opérateur ne déclare aucun dépôt de la forge du cluster pour le projet ${item.project ?? ''}. Déclarez-le avec nexusadm project create --repository, ou ajoutez-le à NEXUS_PROJECTS, puis rechargez la page.`
    : "L'état du change ne peut pas être lu sur la forge pour le moment. Rechargez la page dans un instant.";
}

const CLICK_MERGE = `Cliquez sur « ${actionLabel('merge')} » pour la fusionner sur main.`;

export type StageLine = 'accepted-on-branch' | 'accepted' | 'archive-to-merge' | 'pull-request-to-open';

/** The line under the stage of a card. */
export function stageLine(stage: StageLine, item: BacklogItem): string {
  switch (stage) {
    case 'accepted-on-branch':
      return `L'acceptation est sur la branche ${branch(item)}. ${CLICK_MERGE}`;
    case 'accepted':
      return `« Prêt » valide le change sur la branche main du dépôt ${item.project ?? ''}, sur la forge : une fusion y est vue tout de suite.`;
    case 'archive-to-merge':
      return `L'archive est sur la branche ${branch(item)}. ${CLICK_MERGE}`;
    case 'pull-request-to-open': {
      const changeBranch = item.progress?.known === true ? item.progress.changeBranch : null;
      return changeBranch === null
        ? `Toutes les tâches sont faites. ${CLICK_MERGE}`
        : `Toutes les tâches sont faites sur la branche ${changeBranch}. ${CLICK_MERGE}`;
    }
  }
}

export const NO_ESTIMATE = "Pas encore d'estimation";

/** The launch button while the first run of a repository prepares its cluster project, before the run starts. */
export const PREPARING_PROJECT = 'Préparation du projet…';

/** The estimate after a launching action: median amount and tokens, or `NO_ESTIMATE`. */
export function formatEstimate(estimate: Estimate | null): string {
  const median = estimate?.median ?? null;
  return median === null ? NO_ESTIMATE : `${formatEuros(median.totalMicros)} · ${formatTokens(median.tokens)} · estimation`;
}

export const CORRECTIONS_REQUIRED = 'Saisissez les corrections à apporter au change.';

/** The hint of « Corrections à apporter » while the review of the change reads revise with `blocking` Blockers. */
export function RESOLVE_HINT(blocking: number): string {
  return blocking === 1
    ? 'Laissez le champ vide pour corriger le 1 bloquant de la relecture, ou écrivez les corrections à faire à sa place.'
    : `Laissez le champ vide pour corriger les ${blocking} bloquants de la relecture, ou écrivez les corrections à faire à leur place.`;
}

export const RUN_ACTIVE =
  "Aucun nouveau run n'a démarré : un run de cette idée est déjà en cours, lancé depuis une autre page. Rechargez la page pour le suivre.";

/** The refusal of the operator for a launch: its title, then what to do. */
export function launchNotStarted(action: BoardAction, refusal: OperatorRefusal | null): string {
  return refusal === null
    ? `Le run n'a pas démarré : l'opérateur l'a refusé sans en donner la raison. Consultez ses journaux, puis cliquez de nouveau sur « ${actionLabel(action)} ».`
    : `Le run n'a pas démarré. ${refusal.title.replace(/\.$/, '')}. ${refusal.hint}`;
}

/** 409 `nothing_to_merge` on « Fusionner ». */
export const NOTHING_TO_MERGE =
  "Aucune branche de ce change n'attend de fusion, rien n'a été fusionné : elle a pu être fusionnée depuis une autre page. Rechargez la page pour voir l'état du change.";

const AGAIN = `cliquez de nouveau sur « ${actionLabel('merge')} »`;

/** 409 `tooling_changed` on « Fusionner »: the card lists the paths under this message. */
export const toolingChanged = (branch: string): string =>
  `${branch} change l'outillage de l'usine (les chemins ci-dessous) : aucune vérification d'une telle branche ne tourne avant le change 1b, aucune vérification n'a tourné et main n'a pas bougé. Retirez ces changements de ${branch}, puis ${AGAIN}.`;

/** 403 `not_an_acceptor` on « Fusionner ». */
export const NOT_AN_ACCEPTOR =
  "Votre compte ne peut pas faire avancer main de ce projet : aucune vérification n'a démarré et main n'a pas bougé. Demandez à l'administrateur du tableau de bord d'ajouter votre compte à NEXUS_DASHBOARD_ACCEPTORS.";

/** The card of a last merge `verified`: the advance of main waits for the forge. */
export const advancePending = ({ commit }: LastMerge): string =>
  `Vérifié : avance de main en attente (${commit ?? 'commit inconnu'}). La forge ou le compte de la porte n'a pas répondu à l'avance, main n'a pas bougé. Si l'attente dure au-delà d'une actualisation, vérifiez le Secret nexus-gate, ou le fichier <NEXUS_CREDENTIALS_DIR>/nexus-gate-token sur Solo.`;

/** Why the new verification after `main_moved` did not start, by the code of the last `verification_refused`; null for another code. */
function refusedAfterMainMoved(b: string, event: GateEvent): string | null {
  const head = 'main a avancé pendant la vérification, rien n\'a été fusionné';
  switch (event.code) {
    case 'tooling_changed':
      return `${head}, et la nouvelle vérification n'a pas démarré : ${b} change les chemins d'outillage ${(event.paths ?? []).join(', ')}. Retirez ces changements de ${b}, puis ${AGAIN}.`;
    case 'reverification_limit':
      return `${head} : main a avancé pendant chacune des 4 dernières vérifications, aucune nouvelle vérification n'a démarré. Quand main est plus calme, ${AGAIN}.`;
    case 'branch_moved':
      return `${head}, et ${b} a reçu un commit après la vérification : aucune nouvelle vérification n'a démarré. Pour vérifier sa nouvelle tête, ${AGAIN}.`;
    default:
      return null;
  }
}

/** Why the verification failed, by the cause of the last `verification_failed`; null for another cause. */
function failedVerification(b: string, event: GateEvent): string | null {
  switch (event.cause) {
    case 'tree_mismatch':
      return `L'arbre sur lequel les tests ont tourné n'est pas la fusion de ${b} et de main dont la vérification est partie, main n'a pas bougé. Pour vérifier de nouveau, ${AGAIN}.`;
    case 'branch_head':
      return `${b} sur la forge ne porte plus le commit que la vérification a poussé, main n'a pas bougé. Pour vérifier sa nouvelle tête, ${AGAIN}.`;
    default:
      return null;
  }
}

/**
 * Why the last merge of a card failed, and what to do; null when it merged or has no recorded end. `last`, the last gate
 * event of a gated card, names the refusal after `main_moved` or the cause of `run_failed`.
 */
export function mergeCause({ branch: b, outcome, forgeStatus }: LastMerge, last: GateEvent | null = null): string | null {
  const gate =
    last === null ? null
    : outcome === 'main_moved' && last.type === 'verification_refused' ? refusedAfterMainMoved(b, last)
    : outcome === 'run_failed' && last.type === 'verification_failed' ? failedVerification(b, last)
    : null;
  if (gate !== null) {
    return gate;
  }
  switch (outcome) {
    case 'conflict':
      return `La fusion de ${b} s'est arrêtée sur un conflit avec main, rien n'a été fusionné. Résolvez le conflit sur ${b}, puis ${AGAIN}.`;
    case 'tests_failed':
      return `Les tests de ${b} fusionnée avec main ont échoué, rien n'a été fusionné. Le run nomme la commande en échec : corrigez ${b}, puis ${AGAIN}.`;
    case 'branch_moved':
      return `${b} a reçu un commit pendant la vérification, rien n'a été fusionné. Pour vérifier sa nouvelle tête, ${AGAIN}.`;
    case 'main_moved':
      return `main a avancé pendant la vérification, rien n'a été fusionné. Pour vérifier ${b} sur la nouvelle tête de main, ${AGAIN}.`;
    case 'forge_refused':
      return forgeStatus === 405
        ? `La forge a refusé la fusion de ${b} (statut 405), rien n'a été fusionné. Autorisez les fusions en avance rapide (fast-forward) dans les réglages du dépôt, puis ${AGAIN}.`
        : `La forge a refusé la fusion de ${b} (statut ${forgeStatus ?? 'inconnu'}), rien n'a été fusionné. Le run donne la réponse de la forge : corrigez ce qu'elle nomme, puis ${AGAIN}.`;
    case 'run_failed':
      return `Le run de fusion de ${b} s'est arrêté avant la fin, rien n'a été fusionné. Le run nomme l'étape en échec : corrigez-la, puis ${AGAIN}.`;
    default:
      return null;
  }
}

/** Why the board could not read the items, and what to do. */
export function boardReadFailure(reason: 'unreachable' | 'rejected'): string {
  return reason === 'unreachable'
    ? "Le serveur du tableau de bord ne répond pas : le tableau n'a pas pu lire les idées. Vérifiez que le serveur tourne, puis rechargez la page."
    : "Le serveur du tableau de bord a refusé la lecture des idées. Rechargez la page dans un instant.";
}

/** What became of the cancellation of a run, and what to do. */
export function cancelMessage(outcome: CancelOutcome): string {
  if (outcome.kind === 'requested') {
    return "Annulation demandée. Le run s'arrête dans quelques secondes, et cette page l'affiche alors comme annulé.";
  }
  switch (outcome.reason) {
    case 'run-finished':
      return "Le run s'est terminé avant l'annulation, rien n'a été arrêté. Son résultat reste affiché sur cette page.";
    case 'run-not-found':
      return "L'opérateur ne liste plus ce run, rien n'a été arrêté. Rechargez la page pour voir son dernier état.";
    case 'unreachable':
      return "L'opérateur n'a pas répondu, rien n'a été arrêté. Réessayez dans un moment.";
    case 'cross-site':
      return "L'annulation venait d'une autre page que celle du tableau de bord, rien n'a été arrêté. Rechargez la page du run, puis recommencez.";
    case 'rejected':
      return "Le serveur du tableau de bord a renvoyé une erreur à l'annulation, rien n'a été arrêté. Rechargez la page, puis recommencez.";
  }
}

/** The line under the title of the kanban page. */
export const boardSummary = (cards: number, clients: number): string =>
  `${cards} ${cards === 1 ? 'carte' : 'cartes'}, ${clients} ${clients === 1 ? 'client' : 'clients'}`;

/** The button under a column that holds more cards than it shows. */
export const moreCards = (count: number): string => (count === 1 ? 'Afficher 1 carte de plus' : `Afficher ${count} cartes de plus`);

/** The error of the view form sent without a name. */
export const VIEW_NAME_REQUIRED = 'Saisissez un nom pour la vue, par exemple « Acme en retard », puis enregistrez.';

/** The notice of a view saved while the browser blocks its storage. */
export const viewKeptOnPage = (name: string): string =>
  `La vue « ${name} » n'est gardée que sur cette page : le navigateur bloque le stockage local de ce site. Autorisez-le dans les réglages du navigateur pour la retrouver à votre prochaine visite.`;

/** Where a run failed outside awf, by the reason code the operator gives. */
const FAILED_AT: Readonly<Record<string, string>> = {
  WorkspaceCloneFailed: 'au clonage du dépôt',
  BranchPushRejected: "à l'envoi de la branche",
  BranchPushFailed: "à l'envoi de la branche",
};

/** The line of a failed or lost run on its card: its status, where it failed, and the summary of the failure. */
export function failureLine(status: 'failed' | 'lost', cause: RunCause): string {
  const where = cause.step !== null ? `à l'étape ${cause.step}` : cause.reason === null ? undefined : FAILED_AT[cause.reason];
  const head = where === undefined ? STATUS[status].label : `${STATUS[status].label} ${where}`;
  return cause.summary === null ? head : `${head} : ${cause.summary}`;
}

const PLAN_FIELD: Record<'priority' | 'milestone', string> = { priority: 'La priorité', milestone: 'La milestone' };

/** Why a change of the priority or the milestone of a card was not saved, the value the card shows again, and what to do. */
export function planFailure(field: 'priority' | 'milestone', reason: PlanFailure, shown: string): string {
  const head = `${PLAN_FIELD[field]} n'a pas été modifiée`;
  switch (reason) {
    case 'unreachable':
      return `${head} : le serveur du tableau de bord ne répond pas. La carte reprend ${shown}. Vérifiez que le serveur tourne, puis choisissez de nouveau.`;
    case 'rejected':
      return `${head} : le serveur du tableau de bord a renvoyé une erreur. La carte reprend ${shown}. Rechargez la page, puis choisissez de nouveau.`;
    case 'cross-site':
      return `${head} : la demande venait d'une autre page que celle du tableau de bord. La carte reprend ${shown}. Rechargez la page du tableau de bord, puis choisissez de nouveau.`;
    case 'item-not-found':
      return `${head} : cette carte n'existe plus, elle a été supprimée depuis l'affichage de la page. Rechargez la page.`;
    case 'milestone-unknown':
      return `${head} : cette milestone n'appartient plus au dépôt de la carte. La carte reprend ${shown}. Refermez puis rouvrez « Modifier » pour relire les milestones, puis choisissez-en une autre.`;
  }
}

/** The note of the panel « Modifier » of a card without repository. */
export const NO_REPOSITORY_MILESTONES = "Cette carte n'a pas de dépôt de la forge : aucune milestone n'est à proposer. Donnez-lui comme projet un dépôt de la forge pour en choisir une.";

export const MILESTONES_LOADING = 'Lecture des milestones…';

/** The note of the panel « Modifier » when the milestones of the repository could not be read. */
export const milestonesUnread = (repository: string): string =>
  `Les milestones de ${repository} n'ont pas pu être lues : le serveur du tableau de bord ne répond pas ou a renvoyé une erreur. La milestone de la carte reste inchangée. Refermez puis rouvrez « Modifier » pour réessayer.`;

/** The note of the panel « Modifier » when the forge was never read for the repository. */
export const milestonesUnavailable = (repository: string): string =>
  `La forge n'a pas encore pu être lue pour ${repository} : aucune milestone n'est à proposer. Refermez puis rouvrez « Modifier » dans quelques minutes.`;

/** The name of the workflow of each action, as a card reads a run of it. */
const RUN_OF_ACTION: Record<RunAction, string> = {
  draft: 'Rédaction du change',
  review: 'Relecture du change',
  accept: 'Acceptation du change',
  revise: 'Traitement des remarques',
  apply: 'Réalisation des tâches',
  sync: 'Mise à jour des spécifications',
  archive: 'Archivage du change',
  merge: 'Fusion du change',
};

const RUN_WORKFLOW: ReadonlyMap<string, string> = new Map(
  (Object.keys(WORKFLOW_OF) as RunAction[]).map((a) => [WORKFLOW_OF[a], RUN_OF_ACTION[a]]),
);

/** The readable name of a workflow; its name as awf writes it for a workflow the board does not launch. */
export const workflowLabel = (workflow: string): string => RUN_WORKFLOW.get(workflow) ?? workflow;

/** The line of an active run: its workflow, then the step X of Y and its name, or the name alone when the total is unknown. */
export function runStepLine(p: RunProgress): string {
  const head = workflowLabel(p.workflow);
  if (p.currentStep === null) {
    return head;
  }
  return p.stepsTotal === null
    ? `${head} · étape : ${p.currentStep}`
    : `${head} · étape ${Math.min(p.stepsDone + 1, p.stepsTotal)} sur ${p.stepsTotal} : ${p.currentStep}`;
}

/** How long a run has been running, to the minute. */
export function runningSince(startedAt: Date, now: Date): string {
  const minutes = Math.max(0, Math.floor((now.getTime() - startedAt.getTime()) / 60_000));
  if (minutes < 1) {
    return "depuis moins d'une minute";
  }
  return minutes < 60 ? `depuis ${minutes} min` : `depuis ${Math.floor(minutes / 60)} h ${String(minutes % 60).padStart(2, '0')}`;
}

/** The tasks of tasks.md that are checked. */
export const tasksLine = (done: number, total: number): string => `${done} ${done <= 1 ? 'tâche' : 'tâches'} sur ${total}`;

/** The value of the bar of the steps of a run, read by a screen reader. */
export const stepsDoneText = (done: number, total: number): string =>
  `${done} ${done <= 1 ? 'étape terminée' : 'étapes terminées'} sur ${total}`;
/** The texts of the answer mode of the discussion panel (design D6 of run-conversation). */
export const ANSWER_RECORDED = 'Votre réponse est enregistrée. Le run reprend.';

export const NO_OPEN_QUESTION = 'La question de ce run a une réponse. Le run reprend ou a déjà repris : suivez-le depuis sa carte.';

export const answerRequired = (question: string): string => `Répondez à « ${question} » avant d'envoyer.`;

/** Why the answer to `question` is not recorded, and what to do. */
export function answerNotRecorded(question: string, reason: 'unreachable' | 'rejected'): string {
  return reason === 'unreachable'
    ? `Votre réponse à « ${question} » n'est pas enregistrée : le serveur du tableau de bord ne répond pas. Votre réponse reste dans le formulaire ; vérifiez que le serveur tourne, puis envoyez de nouveau.`
    : `Votre réponse à « ${question} » n'est pas enregistrée : le serveur a refusé la réponse. Rechargez la page, la question a peut-être changé ; votre réponse reste dans le formulaire.`;
}

/** Why the panel could not read the conversation of the run, and what to do. */
export function conversationReadFailure(reason: 'unreachable' | 'rejected'): string {
  return reason === 'unreachable'
    ? "Le serveur du tableau de bord ne répond pas : la question du run n'a pas pu être lue. Vérifiez que le serveur tourne, puis rechargez la page."
    : 'Le serveur du tableau de bord a refusé la lecture de la question du run. Rechargez la page dans un instant.';
}
