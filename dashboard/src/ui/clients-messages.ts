import type { ClientsFailure } from '../application/clients';
import type { ClientShow } from '../domain/clients';

const WHY: Record<ClientsFailure, string> = {
  unreachable: 'le serveur du dashboard ne répond pas',
  rejected: 'le serveur du dashboard a rencontré un problème',
};

/** The list could not be read: what, why, what to do. */
export function failedList(reason: ClientsFailure): { what: string; detail: string } {
  return reason === 'unreachable'
    ? {
        what: "La liste des clients n'a pas pu être chargée.",
        detail: 'Le serveur du dashboard ne répond pas. Vérifiez que le dashboard est démarré et que votre connexion fonctionne, puis réessayez.',
      }
    : {
        what: "La liste des clients n'a pas pu être chargée.",
        detail: 'Le serveur du dashboard a rencontré un problème en la lisant. Réessayez dans un instant ; si cela continue, consultez les journaux du serveur.',
      };
}

/** The figures could not be computed; the list stays usable. */
export function failedOverview(reason: ClientsFailure): string {
  return `Les chiffres des clients n'ont pas pu être calculés : ${WHY[reason]}. La liste ci-dessous reste à jour.`;
}

/** The favorite could not be changed; the mark is back to what it was. */
export function failedFavorite(name: string, favorite: boolean, reason: ClientsFailure): string {
  const action = favorite ? "n'a pas pu être ajouté aux favoris" : "n'a pas pu être retiré des favoris";
  const kept = favorite ? "Le client n'est pas en favori." : 'Le client reste en favori.';
  const todo = reason === 'unreachable' ? 'Réessayez dans un instant.' : 'Réessayez ; si cela continue, consultez les journaux du serveur.';
  return `${name} ${action} : ${WHY[reason]}. ${kept} ${todo}`;
}

/** The empty list of each filter: what it means, and where to look instead. */
export const EMPTY: Record<ClientShow, { title: string; hint: string }> = {
  active: { title: "Aucun client n'a de carte ouverte", hint: 'Choisissez « Tous » pour voir chaque client de la forge.' },
  favorites: { title: 'Aucun client en favori', hint: "Marquez un client d'une étoile dans la liste « Tous » pour le retrouver ici." },
  failed: { title: "Aucun run en échec sur les dernières 24 heures", hint: 'Les clients dont un run échoue ou se perd apparaissent ici pendant 24 heures.' },
  all: { title: 'Aucun client sur la forge', hint: "Un client apparaît dès qu'un dépôt de la forge lui appartient." },
};

export const emptySearch = (q: string): { title: string; hint: string } => ({
  title: `Aucun client ne correspond à « ${q} »`,
  hint: "Vérifiez l'orthographe, ou effacez la recherche pour revoir la liste.",
});
