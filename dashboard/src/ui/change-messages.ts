import type { WaiverField } from '../domain/waiver';

export const NO_ITEM =
  "Cette adresse ne désigne aucun élément : le paramètre item manque. Ouvrez le change depuis « Voir le change » sur sa carte du tableau.";

export const LOAD_FAILED =
  "La page du change n'a pas pu être lue : le serveur du tableau de bord ne répond pas ou a refusé la lecture. Vérifiez que le serveur tourne, puis rechargez la page.";

export const NO_CHANGE =
  "Cet élément ne porte pas de change : il n'a ni relecture ni contrôle à lever. Ouvrez depuis le tableau un élément qui porte un change.";

export const NO_REVIEW = "Ce change n'a pas encore été relu. Lancez sa relecture avec « Faire relire » sur sa carte du tableau.";

export const UNREADABLE =
  "La relecture enregistrée sur la branche de rédaction ne peut pas être lue : son fichier egm-review.json ne suit pas le format attendu. Relancez « Faire relire » sur la carte du tableau pour l'écrire à nouveau.";

export const REVIEW_FAILED =
  "La relecture n'a pas pu être lue : le serveur du tableau de bord ne répond pas ou a refusé la lecture. Rechargez la page dans un moment.";

export const WAIVERS_FAILED =
  "Les contrôles levés n'ont pas pu être lus : le serveur du tableau de bord ne répond pas ou a refusé la lecture. Rechargez la page dans un moment.";

export const NO_WAIVER = 'Aucun contrôle levé pour ce change.';

export const LOCAL_WRITES = "Pour enregistrer une levée, ouvrez le tableau de bord sur localhost : cette adresse n'a pas la connexion Forgejo.";

export const WRITE_FAILED =
  "La levée n'a pas été enregistrée : le serveur du tableau de bord ne répond pas ou a refusé l'écriture. Vos saisies restent dans le formulaire ; réessayez dans un moment.";

/** What each field of the waiver form needs, said when the form or the server refuses it. */
export const FIELD_ERROR: Readonly<Record<WaiverField, string>> = {
  gate: "Ce nom de contrôle n'est pas valide. Saisissez le nom du contrôle en minuscules, chiffres et tirets, par exemple scope.",
  reason: 'La raison est vide ou tient sur plusieurs lignes. Saisissez la raison de la levée sur une seule ligne.',
  days: 'Une levée dure 30 jours au plus. Saisissez une durée de 1 à 30 jours.',
  author: 'Votre nom est vide ou tient sur plusieurs lignes. Saisissez votre nom sur une seule ligne.',
};

export const recorded = (change: string, gate: string, expiry: string): string =>
  `Levée enregistrée. Les prochains runs de ${change} passent le contrôle ${gate} jusqu'au ${expiry}.`;
