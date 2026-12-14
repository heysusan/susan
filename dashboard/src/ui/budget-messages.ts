/** La page Budget sans le marqueur d'écriture (`data-local-writes` différent de `"true"`). */
export const NO_FORM =
  "Pour modifier un plafond, ouvrez le tableau de bord sur localhost, ou demandez à l'administrateur d'activer la connexion Forgejo.";

export const NOT_AN_AMOUNT =
  "Ce plafond n'est pas lisible. Saisissez un nombre, deux décimales au plus pour les euros, ou videz le champ pour retirer le plafond.";

export const SAVED = 'Plafonds enregistrés. Ils valent pour ce mois-ci et les suivants.';

export const LOAD_FAILED =
  "Le budget n'a pas pu être lu : le serveur du tableau de bord ne répond pas ou a refusé la lecture. Vérifiez que le serveur tourne, puis rechargez la page.";

export const unknownProject = (project: string): string =>
  `Le projet ${project} est inconnu du tableau de bord : aucun budget ne porte ce nom. Vérifiez le nom dans l'adresse, ou revenez à la liste des runs.`;

const WRITE_REFUSED: Readonly<Record<string, string>> = {
  sign_in_required:
    "Le plafond n'a pas changé. Modifier un plafond demande la connexion Forgejo, absente sur cette adresse. Ouvrez le tableau de bord sur localhost pour le faire.",
  cross_site_request:
    "Le plafond n'a pas changé : la demande venait d'une autre page que celle du tableau de bord. Rechargez la page du tableau de bord, puis recommencez.",
};

/** Ce qui s'est passé, pourquoi et quoi faire, pour une écriture des plafonds refusée par `code` (`null` : le serveur ne répond pas). */
export function writeFailure(code: string | null): string {
  if (code === null) {
    return "Le plafond n'a pas changé : le serveur du tableau de bord ne répond pas. Vérifiez que le serveur tourne, puis recommencez.";
  }
  return (
    WRITE_REFUSED[code] ??
    "Le plafond n'a pas changé : le serveur du tableau de bord a refusé la demande. Rechargez la page, puis recommencez."
  );
}
