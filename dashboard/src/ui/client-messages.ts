import type { ClientsFailure } from '../application/clients';

/** A message of the page of a client: what happened, then why and what to do. */
export interface ClientMessage {
  readonly what: string;
  readonly detail: string;
}

export const NO_OWNER: ClientMessage = {
  what: "L'adresse n'indique aucun client.",
  detail: 'Ouvrez un client depuis la liste des clients.',
};

export const unknownClient = (owner: string): ClientMessage => ({
  what: `Aucun client ne s'appelle « ${owner} ».`,
  detail: "Ce nom ne désigne aucun propriétaire de dépôt sur la forge ni aucune carte. Vérifiez l'adresse, ou choisissez le client dans la liste des clients.",
});

export const unlistedClient = (owner: string): ClientMessage => ({
  what: "La liste des dépôts de la forge n'a pas encore été lue.",
  detail: `Le tableau de bord ne sait donc pas encore si « ${owner} » est un client. Réessayez dans une minute ; si la liste reste absente, vérifiez la connexion du tableau de bord à Forgejo.`,
});

export function failedClient(owner: string, reason: ClientsFailure): ClientMessage {
  const what = `Le client « ${owner} » n'a pas pu être chargé.`;
  return reason === 'unreachable'
    ? { what, detail: 'Le serveur du dashboard ne répond pas. Vérifiez que le dashboard est démarré et que votre connexion fonctionne, puis réessayez.' }
    : { what, detail: 'Le serveur du dashboard a rencontré un problème en le lisant. Réessayez dans un instant ; si cela continue, consultez les journaux du serveur.' };
}

export const unreadMilestones = (repositories: readonly string[]): string =>
  `Les milestones de ${repositories.join(', ')} n'ont pas pu être lues : elles ne figurent pas sur cette page. Rechargez la page pour les lire à nouveau.`;

export const EMPTY_CLIENT: ClientMessage = {
  what: 'Aucune carte pour ce client.',
  detail: "Créez une idée pour l'un de ses dépôts : sa carte apparaîtra ici, dans le couloir du dépôt.",
};

export const PROGRESS_UNREAD = "L'avancement de cette milestone n'a pas pu être lu. Rechargez la page pour le lire à nouveau.";
