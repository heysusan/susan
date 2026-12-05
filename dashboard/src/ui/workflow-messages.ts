import { GraphRenderingError, NotAWorkflowError, WorkflowSyntaxError } from '../application/errors';
import type { WorkflowFailure } from '../application/run-workflow';
import { StepAlreadyExistsError } from '../domain/workflow';

export interface Notice {
  readonly kind: 'ok' | 'err';
  readonly text: string;
  /** Action proposée avec le message, par exemple « Annuler » après une suppression. */
  readonly action?: { readonly label: string; readonly run: () => void };
}

/**
 * Messages de l'éditeur : ce qui s'est passé, pourquoi, quoi faire. Jamais le texte d'une exception ni une trace.
 * `null` pour une erreur que l'éditeur ne connaît pas : l'appelant la relance.
 */
export function noticeFor(error: unknown): Notice | null {
  if (error instanceof WorkflowSyntaxError) {
    const where = error.line === null ? '' : ` à la ligne ${error.line}`;
    return err(`Le YAML n'a pas pu être lu${where}. Le workflow affiché n'a pas changé. Vérifiez l'indentation et les deux-points près de cette ligne, puis cliquez de nouveau sur Charger le YAML.`);
  }
  if (error instanceof NotAWorkflowError) {
    const why = {
      'no-states': 'la clé « states » est absente',
      'no-initial': 'la clé « initial » manque dans « states »',
      'bad-step': "une étape de « states » n'est pas un bloc de champs (type, command…)",
    }[error.reason];
    return err(`Ce YAML ne décrit pas un workflow : ${why}. Le workflow affiché n'a pas changé. Corrigez ce point dans la zone YAML, puis cliquez de nouveau sur Charger le YAML.`);
  }
  if (error instanceof StepAlreadyExistsError) {
    return err(`Une étape nommée « ${error.step} » existe déjà. Choisissez un autre nom.`);
  }
  if (error instanceof GraphRenderingError) {
    return err(GRAPH_NOT_DRAWN);
  }
  return null;
}

const err = (text: string): Notice => ({ kind: 'err', text });

export const EMPTY_NAME: Notice = err("Le nom d'une étape ne peut pas être vide. Saisissez un nom, par exemple « build ».");
export const DRAFT_RESTORED: Notice = {
  kind: 'ok',
  text: 'Brouillon repris depuis ce navigateur. Le bouton « Nouveau » repart du workflow d\'exemple.',
};

export const GRAPH_NOT_DRAWN =
  "Le graphe n'a pas pu être dessiné, mais le YAML ci-dessous reste à jour. Vérifiez que chaque lien (on_success, on_failure, corps de boucle) pointe vers une étape qui existe.";
export const COPIED: Notice = { kind: 'ok', text: 'YAML copié dans le presse-papiers.' };
export const COPY_REFUSED: Notice = err('Le navigateur a refusé la copie. Le YAML est sélectionné : copiez-le avec Ctrl+C.');

/** Ce qui s'est passé, pourquoi, quoi faire, quand le workflow d'un run ne s'affiche pas. `servers` propose la page des serveurs. */
export function workflowFailure(reason: WorkflowFailure): { what: string; why: string; todo: string; servers: boolean } {
  switch (reason) {
    case 'unreachable':
      return {
        what: "Le workflow n'a pas pu être chargé.",
        why: 'Le serveur du dashboard ne répond pas.',
        todo: 'Vérifiez que le dashboard est démarré et que votre connexion fonctionne, puis rechargez la page.',
        servers: false,
      };
    case 'rejected':
      return {
        what: "Le workflow n'a pas pu être chargé.",
        why: 'Le serveur du dashboard a rencontré un problème en traitant la demande.',
        todo: 'Rechargez la page dans un instant. Si le problème continue, consultez les journaux du serveur.',
        servers: false,
      };
    case 'run-not-found':
      return {
        what: "Ce run n'a pas été trouvé.",
        why: "Il n'existe pas ou n'est plus dans l'historique d'AWF.",
        todo: 'Choisissez un autre run dans le tableau de bord.',
        servers: false,
      };
    case 'run-has-no-server':
      return {
        what: "Le workflow de ce run n'est pas consultable.",
        why: "Ce run n'a été lu que dans le dossier d'états d'AWF : aucun serveur enregistré ne l'a produit, donc il n'y a pas de serveur à interroger.",
        todo: "Enregistrez le serveur awf serve du projet. S'il a exécuté ce run, il apparaîtra avec son projet et son workflow sera consultable.",
        servers: true,
      };
    case 'workflow-not-held':
      return {
        what: "Le workflow de ce run n'est pas consultable.",
        why: 'Le tableau de bord ne détient pas le fichier de ce workflow, et la source de ce run ne garde pas de définition.',
        todo: 'Ajoutez le dossier qui contient ce fichier aux dossiers de workflows du tableau de bord (NEXUS_DASHBOARD_WORKFLOW_DIRS), puis rechargez la page.',
        servers: false,
      };
    case 'server-not-registered':
      return {
        what: "Le workflow de ce run n'est pas consultable.",
        why: "Le serveur qui a produit ce run n'est plus enregistré.",
        todo: 'Enregistrez-le de nouveau dans la page des serveurs.',
        servers: true,
      };
    case 'workflow-not-found':
      return {
        what: "Le serveur ne connaît plus ce workflow.",
        why: "Il a été renommé ou supprimé depuis l'exécution de ce run, et AWF ne garde pas la définition d'un run.",
        todo: "Le run reste consultable dans le tableau de bord ; son workflow ne l'est plus.",
        servers: false,
      };
    case 'server-unreachable':
      return {
        what: "Le serveur de ce run ne répond pas.",
        why: "Il est arrêté, ou ce qui répond à son adresse n'est pas awf serve.",
        todo: 'Vérifiez dans la page des serveurs que le serveur est joignable, puis rechargez la page.',
        servers: true,
      };
  }
}
