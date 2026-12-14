# Design : Positronic

Ce document décrit Positronic, le design du tableau de bord et de l'éditeur de workflows. Positronic remplace le
design flat, « less is more », que ce fichier décrivait auparavant. La décision et les alternatives écartées sont dans
la section « Décision d'architecture : Positronic remplace `tools/DESIGN.md` » du change
[`dashboard-positronic`](../../openspec/changes/dashboard-positronic/design.md). La maquette de référence est
`docs/maquettes/positronic.html` de `heysusan/susan-dev` ; en cas d'écart entre la maquette et le change,
le change fait foi.

Les jetons sont dans `dashboard/positronic.css`, chargé par chaque page HTML avant la première peinture. Les
propriétés personnalisées héritent à travers les racines d'ombre : les composants les lisent par `var(--pos-…)` sans
les redéclarer. Le préfixe `--pos-` est l'interface de thème des composants.

## Principes

- **Un seul accent par édition.** L'édition (Solo ou Nexus, écrite en `data-edition` sur `<html>`) fixe l'accent :
  bleu pour Solo, violet pour Nexus. L'accent désigne l'action, la sélection, le focus et les boîtes de pictogramme.
- **Le vert et le rouge réservés au succès et à l'échec**, toujours avec un glyphe et un texte.
- **Des cartes sur un fond de page gris.** Le contenu se pose dans des cartes blanches à ombre unique
  (`--pos-shadow`) ; en thème sombre, l'ombre devient transparente et un filet (`--pos-edge`) la remplace.
- **Des pictogrammes en boîte teintée** dans la navigation et les cartes de chiffres.
- **Les contrôles d'une carte dans son en-tête.** Les filtres, les boutons et les onglets d'une zone vont dans
  l'en-tête de la carte qu'ils concernent.
- **Deux thèmes complets.** Chaque couleur se déclare une fois par `light-dark(clair, sombre)`. Sans choix enregistré,
  le thème suit `prefers-color-scheme` ; `data-theme="light"` ou `data-theme="dark"` sur `<html>` le force.

## Jetons de couleur

Les jetons sans valeur sombre valent dans les deux thèmes. Les accents de base sont ceux de Solo ; ceux de Nexus sont
déclarés sous `:root[data-edition="nexus"]`.

| Jeton | Clair | Sombre | Usage |
|---|---|---|---|
| `--pos-page` | `#F4F6FA` | `#0D121C` | Fond de page |
| `--pos-paper` | `#FFFFFF` | `#151C2A` | Cartes, entrée active de la navigation |
| `--pos-surface` | `#EEF1F6` | `#1B2333` | Survol d'une ligne ou d'une entrée |
| `--pos-ink` | `#111827` | `#E7EBF2` | Texte |
| `--pos-muted` | `#5B6474` | `#9AA4B5` | Texte secondaire, navigation inactive |
| `--pos-line` | `#E3E7EE` | `#263044` | Filets, séparateurs |
| `--pos-line-strong` | `#CBD2DD` | `#34405A` | Filet appuyé, bord des boutons et des puces |
| `--pos-field-border` | `#868F9F` | `#66738E` | Bord des champs (`input`, `select`, `textarea`), 3,26:1 en clair et 3,58:1 en sombre sur `--pos-paper` |
| `--pos-shadow-color` | `rgb(17 24 39 / .04)` | `transparent` | Couleur de l'ombre |
| `--pos-shadow` | `0 3.5px 5.5px var(--pos-shadow-color), 0 1px 2px var(--pos-shadow-color)` | même géométrie | Seule ombre |
| `--pos-edge` | `transparent` | `rgb(255 255 255 / .06)` | Filet des cartes |
| `--pos-accent` Solo | `#2563EB` | `#7EA6FF` | Action, sélection, focus, boîte de pictogramme |
| `--pos-accent-strong` Solo | `#1D4ED8` | `#A3BFFF` | Survol, onglet actif |
| `--pos-accent-tint` Solo | `#EEF3FE` | `#1C2840` | Ligne sélectionnée, éclat du statut |
| `--pos-accent` Nexus | `#6D28D9` | `#B69CFF` | Idem, édition Nexus |
| `--pos-accent-strong` Nexus | `#5B21B6` | `#CDBBFF` | Idem, édition Nexus |
| `--pos-accent-tint` Nexus | `#F3EFFD` | `#261E3D` | Idem, édition Nexus |
| `--pos-on-accent` | `#FFFFFF` | `#0D121C` | Texte et pictogramme sur l'accent |
| `--pos-ok` / `--pos-ok-tint` | `#166534` / `#ECF8F0` | `#4ADE80` / `#13261C` | Succès |
| `--pos-err` / `--pos-err-tint` | `#B91C1C` / `#FDF0F0` | `#F87171` / `#2A1618` | Échec, alerte |
| `--pos-warn` | `#854D0E` | `#FACC15` | Run plus long que d'habitude |

Les ratios de contraste de chaque couple, dans les deux thèmes et les deux éditions, sont dans la section « Contrastes
mesurés (WCAG 2.1) » du change `dashboard-positronic`. `dashboard/src/ui/theme.test.ts` les recalcule depuis
`positronic.css`.

## Espacement, rayons et tailles

| Jeton | Valeur | Usage |
|---|---|---|
| `--pos-s1`, `--pos-s2`, `--pos-s3`, `--pos-s4`, `--pos-s6`, `--pos-s8` | 4, 8, 12, 16, 24, 32 px | Échelle d'espacement de 8 px |
| `--pos-radius-control` | 16 px | Boutons, champs, recherche, entrées de navigation |
| `--pos-radius-card` | 20 px | Cartes |
| `--pos-radius-icon` | 12 px | Boîtes de pictogramme |
| `--pos-card-padding` | 22 px | Marge interne des cartes |
| `--pos-icon-box-nav` | 30 px | Boîte de pictogramme de la navigation |
| `--pos-icon-box-stat` | 45 px | Boîte de pictogramme des cartes de chiffres |
| `--pos-sidebar` / `--pos-rail` | 240 px / 72 px | Barre latérale dépliée, repliée |

Les groupes liés sont à 4 ou 8 px, les zones distinctes à 24 px ou plus. Une cible d'interaction mesure au moins
36 px de haut.

Le seuil du tiroir de navigation n'est pas un jeton : c'est la constante `DRAWER_MAX_WIDTH` (959 px) de
`dashboard/src/ui/shell.ts`, employée par `matchMedia('(max-width: 959px)')` et par la règle `@media` de la feuille du
shell. Une propriété personnalisée ne s'emploie pas dans une requête média.

## Typographie

Pile système, sans police à charger : `--pos-font` (`ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto,
sans-serif`) pour le texte et les titres, `--pos-mono` (`ui-monospace, SFMono-Regular, Menlo, Consolas, monospace`)
pour les identifiants et le YAML.

| Jeton | Taille | Graisse | Usage |
|---|---|---|---|
| `--pos-fs-xl` | 20 px | 600 | Titre de page, logo |
| `--pos-fs-lg` | 16 px | 600 | Titre d'une carte |
| `--pos-fs-body` | 14 px | 400, 500 pour les actions | Contenu, champs, boutons |
| `--pos-fs-sm` | 12 px | 400 | Libellés de champ, en-têtes de colonne, aides, libellé de l'édition |

Interligne 1,5 pour le texte.

## Feuille partagée

`dashboard/src/ui/positronic/sheet.ts` exporte `POSITRONIC_SHEET`, une `CSSStyleSheet` construite une fois. Chaque
composant qui affiche une carte, un bouton, une boîte de pictogramme, un statut, une puce ou une carte de chiffres
l'ajoute à ses `static sheets`. Ses classes se posent sur des éléments natifs :

| Classe | Élément | Rôle |
|---|---|---|
| `pos-card` | `<section>` | Carte : fond `--pos-paper`, ombre `--pos-shadow`, filet `--pos-edge`, rayon `--pos-radius-card`, marge `--pos-card-padding` |
| `pos-card-header` | `<header>` dans la carte | En-tête de carte : titre `<h2>` à gauche, zone `pos-card-tools` à droite |
| `pos-card-tools` | `<div>` dans l'en-tête | Contrôles de la carte |
| `pos-button` | `<button>`, `<a>` | Bouton : `min-height: 36px`, rayon `--pos-radius-control`, retour d'appui |
| `pos-icon` | `<span>` qui contient un SVG en ligne | Boîte de pictogramme, rayon `--pos-radius-icon`, fond `--pos-accent-tint`, glyphe en `--pos-accent` ; avec `data-tone="alert"`, fond `--pos-err-tint` et glyphe en `--pos-err` |
| `pos-stat` | `<section class="pos-card pos-stat">` | Carte de chiffres : boîte `pos-icon` de `--pos-icon-box-stat`, chiffre, libellé |
| `pos-stale` | `<p>` dans une carte `pos-stat` | Mention « peut-être périmé » sous le chiffre, en `--pos-muted` |
| `pos-status` | `<span>` | Statut : glyphe et texte ; la classe `status-<…>` que renvoie `runStatus()` donne la couleur |
| `pos-chip` | `<button aria-pressed>` | Puce de filtre : `min-height: 36px`, rayon `--pos-radius-control` ; avec `aria-pressed="true"`, fond `--pos-accent-tint` et texte `--pos-accent-strong` |

Les pictogrammes sont des SVG en ligne, sans bibliothèque d'icônes.

## Statut d'un run

`statusBadge(view)` de `dashboard/src/ui/dom.ts` renvoie `<span class="pos-status …">` avec le glyphe et le libellé
(`✓ Terminé`, `✕ En échec`, `▶ En cours`), sans fond. `view` est la valeur de `runStatus()`, de `STATUS` ou de
`REQUEST_STATUS` de `labels.ts` ; `dom.ts` n'importe pas `labels.ts`.

## Onglets : `pos-tabs`

`<pos-tabs>` (`dashboard/src/ui/positronic/tabs.ts`) est le seul élément `pos-` enregistré : il porte un comportement
de clavier et d'ancre, et sert la page d'un run et l'éditeur. `definePositronic()` l'enregistre une fois.

| Interface | Description |
|---|---|
| Propriété `tabs` | `readonly { id: string; label: string }[]` |
| Attribut `selected` | L'`id` de l'onglet affiché ; au branchement, `location.hash` le fixe quand il désigne un onglet |
| Événement `tab-change` | `bubbles`, `composed`, `detail: { id }` |
| Panneaux | Les enfants de l'élément, placés par `slot="<id>"` |

Rendu : `role="tablist"`, `role="tab"`, `aria-selected`, flèches gauche et droite ; `location.hash` est mis à jour par
`history.replaceState`.

## Mouvement

Les durées, les courbes et les cas sans animation sont fixés par les exigences suivantes de la capacité `dashboard-ui`
([spec](../../openspec/specs/dashboard-ui/spec.md)) : « Retour d'appui et mouvement au clavier », « Animation du tiroir »,
« Apparition d'une ligne nouvelle », « Éclat du statut », « Barre latérale repliable » et « Mouvement réduit ». Les
courbes sont les jetons `--pos-ease-out`, `--pos-ease-in-out` et `--pos-ease-drawer` de `positronic.css`.

| Jeton | Valeur | Usage |
|---|---|---|
| `--pos-dur-press` | 160 ms | Retour d'appui des boutons, des puces, du logo et des sujets ; entrée du lien d'évitement |
| `--pos-dur-drawer-in` | 250 ms | Entrée du tiroir de navigation et de son voile |
| `--pos-dur-drawer-out` | 200 ms | Sortie du tiroir de navigation et de son voile |
| `--pos-dur-flash` | 600 ms | Éclat du statut d'une ligne |

Les autres durées (120, 125, 150 ms, et 200 ms pour une ligne nouvelle, les avis et la largeur de la barre latérale)
restent écrites en clair.

## Plans

| Jeton | Valeur | Usage |
|---|---|---|
| `--pos-z-topbar` | 1 | Barre du haut, collante |
| `--pos-z-tooltip` | 2 | Info-bulle du rail |
| `--pos-z-nav-scrim` | 5 | Voile du tiroir de navigation, sous 960 px |
| `--pos-z-nav-drawer` | 6 | Tiroir de navigation, sous 960 px |
| `--pos-z-skip-link` | 10 | Lien d'évitement, au-dessus de tout quand il prend le focus |

Aucune feuille n'écrit de nombre en `z-index` : elle lit l'un de ces jetons.

## Accessibilité

- Tout texte atteint un contraste de 4,5:1 sur son fond, dans les deux thèmes et les deux éditions.
- Le focus est visible : contour `--pos-accent`, d'au moins 3:1 sur la page, les cartes, une ligne survolée et la
  carte des sources en alerte.
- Un statut ne repose jamais sur la couleur seule : glyphe et texte l'accompagnent.
- Toute cible d'interaction mesure au moins 36 px de haut.
- Barre repliée, chaque entrée de navigation garde son nom accessible et affiche une info-bulle au survol et au focus.
- Sous 960 px de large, la barre latérale devient un tiroir modal ouvert par le bouton de menu (`aria-expanded`) : le
  focus y entre et y reste, le contenu principal et la barre du haut prennent `inert`, Échap ou un clic sur le voile
  le ferme et rend le focus au bouton.
- La bascule de thème dit le thème actif dans son nom accessible : « Thème clair activé » ou « Thème sombre activé ».
- Avec `prefers-reduced-motion: reduce`, aucune translation ni mise à l'échelle ; les fondus restent.
