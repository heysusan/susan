import type { BacklogFailure } from '../application/backlog';
import type { OperatorRefusal } from '../application/errors';
import { CHANGE_TYPES } from '../domain/backlog';

/** Ce qui s'est passé, pourquoi et quoi faire, pour chaque échec d'une écriture du backlog. `change` est le nom du change de l'idée. */
export function backlogFailure(reason: BacklogFailure, change: string | null): string {
  switch (reason) {
    case 'unreachable':
      return "Le serveur du tableau de bord ne répond pas, rien n'est enregistré. Vérifiez que le serveur tourne, puis recommencez.";
    case 'rejected':
      return "Le serveur du tableau de bord a refusé la demande, rien n'est enregistré. Rechargez la page, puis recommencez.";
    case 'cross-site':
      return "Le tableau de bord n'a rien enregistré : la demande venait d'une autre page que la sienne. Rechargez la page du tableau de bord, puis recommencez.";
    case 'item-not-found':
      return "Cette idée n'existe plus dans le backlog : elle a été supprimée depuis l'affichage de la page. Rechargez la page.";
    case 'change-missing':
      return "Cette idée n'a pas de nom de change, il ne peut donc pas être validé. Saisissez de nouveau l'idée avec un nom de change.";
    case 'change-not-valid':
      return `Le change ${change ?? ''} ne passe pas encore la validation. Le tableau de bord le valide sur la branche main du dépôt de l'idée, où il arrive une fois accepté avec /flow:accept et fusionné ; sur le poste, il le valide dans sa copie locale du dépôt, à mettre à jour avec git pull. Cliquez de nouveau sur « Prêt » après son acceptation.`;
    case 'not-in-backlog':
      return "Cette idée n'est plus au statut « Idée » : son statut a changé depuis l'affichage de la page. Rechargez la page.";
    case 'no-forge-repository':
      return "Le change de cette idée n'a pas été validé : son projet n'a pas de dépôt sur la forge du cluster, ou ce dépôt n'a pas de branche main. Donnez-lui pour projet un dépôt de la forge, sous la forme propriétaire/dépôt : attribuez-le ci-dessous si l'idée n'a pas de projet, sinon saisissez de nouveau l'idée avec ce projet et fermez celle-ci. Cliquez ensuite sur « Prêt ».";
    case 'project-already-set':
      return "Cette idée a déjà un projet, attribué depuis l'affichage de la page : il est conservé. Rechargez la page pour le voir.";
    case 'item-closed':
      return "Cette idée est déjà fermée, depuis une autre page. Rechargez la page : elle n'y apparaît plus.";
  }
}

export const NO_PROJECT =
  "Cette idée n'a pas de projet : le run de rédaction ne sait pas dans quel dépôt travailler. Attribuez-lui un projet ci-dessous, puis cliquez sur « Rédiger le change ».";

export const CLOSE_WARNING =
  "La fermeture retire l'idée du tableau et du backlog, sans arrêter un run en cours. Elle ne s’annule pas.";

export const NO_LOCAL_WRITES =
  'Lancer un run demande la connexion Forgejo, absente sur cette adresse. Ouvrez le tableau de bord sur localhost pour le faire.';

/** Le refus de l'opérateur : son titre, puis ce qu'il faut faire. */
export function notStarted(refusal: OperatorRefusal | null): string {
  return refusal === null
    ? "Le run de rédaction n'a pas démarré : l'opérateur l'a refusé sans en donner la raison. Consultez ses journaux, puis cliquez de nouveau sur « Rédiger le change »."
    : `Le run de rédaction n'a pas démarré. ${refusal.title.replace(/\.$/, '')}. ${refusal.hint}`;
}

export const TITLE_REQUIRED = "Saisissez le titre de l'idée.";
export const PROJECT_REQUIRED = "Saisissez le projet de l'idée : son dépôt sur la forge, par exemple « heysusan/susan-dev ».";
export const REPOSITORY_UNKNOWN =
  'Aucun dépôt de la forge ne porte ce nom. Choisissez un dépôt dans la liste proposée, sous la forme propriétaire/dépôt.';
export const REPOSITORY_NAME_EXPECTED =
  "La liste des dépôts de la forge n'a pas pu être lue. Saisissez le projet sous la forme propriétaire/dépôt, par exemple « heysusan/susan-dev », en vérifiant le nom sur la forge.";
export const CHANGE_INVALID =
  'Le nom du change commence par une lettre minuscule ou un chiffre, puis ne contient que des lettres minuscules, des chiffres et des tirets. Corrigez-le.';
export const CHANGE_TAKEN = 'Ce nom de change est déjà porté par une autre idée du backlog. Choisissez un autre nom.';

/** The types of a change name, each with its dash, joined as a French list: « build-, chore-, … ou test- ». */
const TYPE_LIST = `${CHANGE_TYPES.slice(0, -1).map((t) => `${t}-`).join(', ')} ou ${CHANGE_TYPES[CHANGE_TYPES.length - 1]}-`;

export const CHANGE_UNTYPED = `Le nom du change commence par un type suivi d'un tiret : ${TYPE_LIST}. Par exemple feat-export-csv.`;

export const UNTYPED_NAME =
  `Le nom de change de cette idée ne commence pas par un type, et le pack openspec-tdd arrête la rédaction d'un nouveau change sans type. ` +
  `Saisissez de nouveau l'idée dans « Nouvelle idée » sur la page Backlog, avec un nom qui commence par ${TYPE_LIST}, puis fermez celle-ci.`;
