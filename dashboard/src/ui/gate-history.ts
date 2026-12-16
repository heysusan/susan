import type { GateEvent, GateEventType } from '../domain/backlog';

/** The French label of each type of gate event. */
export const GATE_EVENT: Readonly<Record<GateEventType, string>> = {
  verification_requested: 'Vérification demandée',
  verification_refused: 'Vérification refusée',
  verification_passed: 'Vérification réussie',
  verification_failed: 'Vérification en échec',
  main_moved: 'main a avancé pendant la vérification',
  branch_moved: 'La branche a reçu un commit pendant la vérification',
  forge_refused: "La forge a refusé l'avance de main",
  main_advanced: 'main a avancé au commit vérifié',
};

/** The line of the list when the gate could not be read. */
export const GATE_HISTORY_UNREAD =
  "L'historique de la porte n'a pas pu être lu : le serveur du tableau de bord n'a pas répondu ou a refusé la lecture. Cliquez de nouveau sur « Historique de la porte » dans un instant.";

const AT = new Intl.DateTimeFormat('fr-FR', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });

/** The details of an event after its label: the refusal code and its paths, the cause, the status of the forge. */
function details(e: GateEvent): string[] {
  switch (e.type) {
    case 'verification_refused':
      return [[e.code, (e.paths ?? []).join(', ')].filter((part) => part !== undefined && part !== '').join(' : ')];
    case 'verification_failed':
      return e.cause === undefined ? [] : [e.cause];
    case 'forge_refused':
      return [`statut ${e.status ?? 'inconnu'}, main n'a pas bougé`];
    default:
      return [];
  }
}

/** One line per gate event, most recent first: its time, its label, its details, its commit (7 characters) and its author. */
export function gateHistoryLines(events: readonly GateEvent[]): string[] {
  return [...events].reverse().map((e) =>
    [
      AT.format(e.at),
      GATE_EVENT[e.type],
      ...details(e),
      ...(e.commit === undefined ? [] : [`commit ${e.commit.slice(0, 7)}`]),
      ...(e.author === undefined ? [] : [`par ${e.author}`]),
    ]
      .filter((part) => part !== '')
      .join(' · '),
  );
}
