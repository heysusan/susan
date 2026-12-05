import type { OperatorRefusal } from '../application/errors';
import type { PreparationFailure } from '../application/repository-preparation';
import type { FileAction, ReadinessCheckId } from '../domain/readiness';

export const PREPARE_REPOSITORY = 'Préparer le dépôt';
export const COMMIT_PREPARATION = 'Committer la préparation';
export const CANCEL = 'Annuler';
export const READY_FOR_CYCLE = 'Prêt pour le cycle';
export const NOTHING_TO_COMMIT = "Le dépôt est prêt pour le cycle : il n'y a rien à committer.";
export const MANUAL_ONLY =
  'Aucun fichier proposé ne corrige ces prérequis : corrigez-les dans le dépôt comme indiqué, puis rechargez la page.';
export const COMMITTING = 'Commit en cours…';

/** The name of a prerequisite, before what the server found. */
export const CHECK_LABEL: Record<ReadinessCheckId, string> = {
  factory_runtime: 'Section runtime',
  runtime_image: 'Image des runs',
  openspec: 'OpenSpec',
  languages: 'Registre des langages',
  gitignore: '.gitignore',
};

export const ACTION_LABEL: Record<FileAction, string> = { create: 'Créer', update: 'Modifier' };

export const missing = (n: number): string => (n === 1 ? '1 prérequis manquant' : `${n} prérequis manquants`);

export const panelTitle = (repository: string): string => `Préparer le dépôt ${repository}`;

export const loading = (repository: string): string => `Lecture du dépôt ${repository}…`;

/** What the commit did, for the person. */
export function committed(branch: string, commit: string | null): string {
  return commit === null
    ? "Le dépôt ne manquait de rien : aucun commit n'a été fait."
    : `La préparation est committée sur ${branch} (${commit.slice(0, 8)}). Le dépôt est relu ci-dessous.`;
}

/** Why the readiness could not be read, or the commit not made, and what to do. */
export function preparationFailure(reason: PreparationFailure, refusal: OperatorRefusal | null): string {
  switch (reason) {
    case 'unreachable':
      return "Le serveur du tableau de bord ne répond pas : rien n'a été committé. Vérifiez votre connexion, puis réessayez.";
    case 'sign-in':
      return 'Committer la préparation demande le tableau de bord sur localhost ou derrière la connexion Forgejo. Ouvrez-le ainsi, puis réessayez.';
    case 'cross-site':
      return "La demande vient d'un autre site et n'a pas été envoyée. Ouvrez le tableau de bord directement, puis réessayez.";
    case 'outdated':
      return "Le dépôt a changé depuis sa lecture : rien n'a été committé. La liste ci-dessous est relue ; vérifiez-la, puis committez de nouveau.";
    case 'refused':
      return refusal === null
        ? "Le serveur a refusé la demande sans en donner la raison : rien n'a été committé. Rechargez la page, puis réessayez."
        : `${refusal.title.replace(/\.$/, '')}. ${refusal.hint}`;
  }
}
