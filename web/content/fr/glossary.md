---
title: "Glossaire"
description: "Termes employés sur ce site et dans la suite Susan."
---

**Usine logicielle IA (AI software factory).** L'ensemble de la suite Susan : des agents de développement exécutent des workflows sur votre code dans des conteneurs, un tableau de bord suit chaque run, et une personne de votre équipe répond aux questions que posent les runs.

**Workflow.** Un fichier YAML qui décrit les étapes que suit un agent d'IA, exécuté par [AWF](https://github.com/awf-project/cli).

**Run.** Une exécution d'un workflow, dans son propre conteneur. Un run se termine en `completed`, `failed`, `cancelled` ou `lost` (son conteneur a disparu).

**Item.** Une unité de travail que suit le tableau de bord, comme une demande. Un item peut lancer plusieurs runs.

**Opérateur.** Le service `nexus-operator`. Il lance les runs en Jobs Kubernetes ou en conteneurs Docker et les suit jusqu'à leur fin.

**Tableau de bord.** Le service `nexus-dashboard`. Il montre les items, les runs et les questions que les runs posent à une personne.

**Projet.** Un dépôt et ses runs. Sur un cluster, un projet est un namespace préparé et une ressource `Project` qui porte son dépôt ; sur un poste, une entrée `<projet>=<dépôt>` de `NEXUS_PROJECTS`, ou `<projet>` seul pour un projet sans dépôt.

**Pack.** Un ensemble de workflows installés ensemble, comme `packs/factory`.

**Accès.** Un compte du cluster aux droits limités et à durée fixe, accordé dans une fenêtre de confirmation avec `nexusadm grant request`.

**Configuration.** Une des deux façons d'installer Susan : [poste unique](../setups/workstation/) ou [homelab](../setups/homelab/).
