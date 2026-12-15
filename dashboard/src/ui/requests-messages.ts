import type { OperatorRefusal } from '../application/errors';
import type { LoadFailure } from '../application/usecases';
import type { RequestKind } from '../domain/agent-request';

export const KIND: Record<RequestKind, string> = {
  decision: 'Décision',
  validation: 'Validation',
  'failure-triage': "Triage d'échec",
};

/** Ce qui se passera si personne ne répond, par genre : l'option recommandée n'est appliquée que si l'action se défait. */
export const NO_ANSWER: Record<RequestKind, (recommended: string | null) => string> = {
  decision: (r) => (r === null ? "Sans réponse à l'échéance, la demande reste ouverte et une alerte part." : `Sans réponse à l'échéance, l'option recommandée « ${r} » est appliquée.`),
  'failure-triage': (r) => (r === null ? "Sans réponse à l'échéance, la demande reste ouverte et une alerte part." : `Sans réponse à l'échéance, l'option recommandée « ${r} » est appliquée.`),
  validation: () => "Une validation n'est jamais décidée à votre place : sans réponse à l'échéance, la demande reste ouverte et une alerte part.",
};

export const ANSWER_REQUIRED = 'Choisissez une option ou écrivez votre réponse, puis envoyez.';

export const ANSWERED = (question: string): string => `Votre réponse à « ${question} » est enregistrée. Le run reprend.`;

export const ALREADY_ANSWERED =
  "Quelqu'un a déjà répondu à cette demande : la première réponse est conservée. La demande quitte la liste.";

export const NOT_RESUMED =
  "Votre réponse est enregistrée, mais le run n'a pas repris. Elle est conservée : relancez la reprise.";

/** Ajoute au message d'une reprise qui échoue ce que l'opérateur a dit de son refus : son titre, puis ce qu'il faut faire. */
export function withRefusal(text: string, refusal: OperatorRefusal | null): string {
  return refusal === null ? text : `${text} L'opérateur a refusé la reprise : ${refusal.title.replace(/\.$/, '')}. ${refusal.hint}`;
}

export const RESUMED = 'La reprise du run est ordonnée.';

export const RESUME_FAILED = "La reprise n'a pas abouti de nouveau. Votre réponse reste enregistrée ; réessayez dans un moment.";

export function failedAnswer(reason: LoadFailure): string {
  return reason === 'unreachable'
    ? "Le serveur du tableau de bord ne répond pas, votre réponse n'est pas partie. Elle reste dans le formulaire : vérifiez que le serveur tourne, puis envoyez-la de nouveau."
    : "Le serveur du tableau de bord a refusé la réponse. Rechargez la page : la demande a peut-être changé. Votre réponse reste dans le formulaire.";
}

/** The options of the decision of a review, `proceed`, `revise` and `abandon`, as the card reads them; the value sent stays the option. */
export const OPTION_LABEL: Readonly<Record<string, string>> = {
  proceed: 'Accepter malgré les bloquants',
  revise: 'Réviser le change',
  abandon: 'Abandonner le change',
};

export const REVIEW_DECISION = (change: string, blockers: number): string =>
  `La relecture de ${change} a trouvé ${blockers} ${blockers === 1 ? 'bloquant' : 'bloquants'}. Que décidez-vous ?`;
