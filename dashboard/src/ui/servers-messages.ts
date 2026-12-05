import type { RegistrationOutcome } from '../application/servers';
import type { UnreachableReason } from '../domain/server';

/** Texte d'aide du serveur injoignable : ce qui se passe, pourquoi, quoi faire. */
export const UNREACHABLE: Record<UnreachableReason | 'unknown', string> = {
  timeout: "N'a pas répondu en 2 secondes. Vérifiez qu'awf serve tourne et que l'adresse est accessible depuis cette machine.",
  refused: "Aucun serveur n'écoute à cette adresse, ou l'adresse est introuvable. Lancez awf serve dans le projet, puis vérifiez à nouveau.",
  not_awf: "Quelque chose répond à cette adresse, mais pas l'API d'awf serve. Vérifiez l'adresse et le port.",
  tls: "La connexion sécurisée a échoué : le certificat du serveur n'est pas reconnu, le serveur a rejeté le certificat du dashboard, ou il ne parle pas TLS à cette adresse. Vérifiez les fichiers ca, client_cert et client_key de la directive serve_tls, puis vérifiez à nouveau.",
  plaintext: "Cette adresse est en http alors que le dashboard est configuré pour le TLS mutuel : aucune requête n'a été envoyée. Retirez ce serveur, puis enregistrez-le avec son adresse https, celle du proxy placé devant awf serve.",
  unknown: 'Le serveur ne répond pas. Vérifiez qu\'awf serve tourne, puis vérifiez à nouveau.',
};

export const NAME_REQUIRED = 'Donnez le nom du projet que sert ce serveur, par exemple park.';
export const URL_REQUIRED = "Donnez l'adresse du serveur, par exemple http://127.0.0.1:2511.";

/** Message d'un champ refusé par le dashboard. */
export function refusedMessage(outcome: Extract<RegistrationOutcome, { kind: 'refused' }>): string {
  if (outcome.field === 'name') {
    return outcome.problem === 'taken'
      ? 'Un serveur porte déjà ce nom. Choisissez un autre nom, ou retirez le serveur existant.'
      : "Ce nom n'est pas valide : il est vide ou dépasse 64 caractères. Donnez le nom du projet que sert ce serveur.";
  }
  return outcome.problem === 'taken'
    ? 'Cette adresse est déjà enregistrée. Retirez d\'abord le serveur existant pour la réenregistrer sous un autre nom.'
    : "Cette adresse n'est pas valide. Saisissez une adresse complète, sans identifiant ni paramètres, par exemple http://127.0.0.1:2511.";
}

export function failedRegistration(reason: 'unreachable' | 'rejected' | 'not-found'): string {
  return reason === 'unreachable'
    ? "L'enregistrement n'a pas abouti : le serveur du dashboard ne répond pas. Votre saisie est conservée. Réessayez dans un instant."
    : "L'enregistrement n'a pas abouti : le serveur du dashboard a rencontré un problème. Votre saisie est conservée. Réessayez ; si cela continue, consultez ses journaux.";
}

export function failedRemoval(name: string, reason: 'unreachable' | 'rejected' | 'not-found'): string {
  return reason === 'unreachable'
    ? `Le serveur « ${name} » n'a pas pu être retiré : le serveur du dashboard ne répond pas. Il reste dans la liste. Réessayez dans un instant.`
    : `Le serveur « ${name} » n'a pas pu être retiré : le serveur du dashboard a rencontré un problème. Il reste dans la liste. Réessayez ; si cela continue, consultez ses journaux.`;
}
