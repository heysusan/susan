import type { CostsFailure } from '../application/costs';

export const EMPTY_MONTH = 'Aucun run ce mois-ci. Les coûts apparaissent dès le premier run.';

const UNREACHABLE =
  "Les coûts n'ont pas pu être lus : le tableau de bord ne répond pas. Aucun montant n'est perdu, les coûts se recalculent à partir des runs. Rechargez la page dans un instant.";
const REJECTED =
  "Les coûts n'ont pas pu être lus. Aucun montant n'est perdu. Rechargez la page ; si le problème continue, consultez le journal du tableau de bord.";

export function failedCosts(reason: CostsFailure): string {
  return reason === 'unreachable' ? UNREACHABLE : REJECTED;
}
