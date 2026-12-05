---
title: "Votre usine logicielle IA, sur les machines de votre choix"
titleAccent: "usine logicielle IA"
description: "Susan est une usine logicielle IA sous licence Apache 2.0. Des agents de développement travaillent sur votre code dans des conteneurs, un tableau de bord montre chaque run, et une personne de votre équipe prend les décisions."
lead: "Confiez vos changements à des agents de développement et gardez la main sur les décisions. Susan lance chaque workflow dans son propre conteneur, suit chaque run (une exécution d'un workflow) dans un seul tableau de bord, et s'arrête pour interroger une personne de votre équipe quand un choix se présente. Elle tourne aujourd'hui sur votre ordinateur, et bientôt sur le homelab que partage votre équipe."
ctaPrimary: "Essayer sur votre poste"
ctaHomelab: "ou sur votre homelab"
proof: "Usine logicielle IA · Sous licence Apache 2.0, code pas encore publié"
runviz:
  queued: "en file"
  running: "en cours"
  asked: "question posée"
  completed: "terminé"
  inbox: "À traiter par vous"
  question: "Sur quelle branche envoyer le changement ?"
  answer: "Répondre"
  given: "main"
  caption: "Un run du workflow ask pose sa question et s'arrête. Vous répondez dans le tableau de bord, et un second run repart de votre réponse."
tagline: "Les agents font le travail. Votre équipe prend les décisions."
problem:
  title: "Un agent dans un terminal ne fait pas une usine"
  before:
    label: "Un agent dans votre terminal"
    items:
      - "Il s'arrête dès que vous fermez le terminal ou que votre portable se met en veille."
      - "Sa question attend dans une fenêtre que personne ne regarde."
      - "Ensuite, personne ne peut dire ce qu'il a fait ni ce qu'il a coûté en jetons."
  after:
    label: "Le même travail dans Susan"
    items:
      - "Chaque run vit dans son propre conteneur, indépendant de votre terminal."
      - "Sa question apparaît dans la vue « À traiter par vous », et le run reprend dès que vous répondez."
      - "Chaque run garde son issue et les jetons consommés, modèle par modèle."
benefits:
  title: "Ce que votre équipe y gagne"
  items:
    - title: "Une chaîne de production pour vos changements"
      visual: "line"
      text: "Confiez des changes OpenSpec (une proposition, une conception et une liste de tâches écrites). Les workflows factory en appliquent plusieurs en parallèle, un worktree git chacun, écrivent le test avant le code de chaque tâche, puis les fusionnent un par un et lancent votre test de bout en bout."
    - title: "Tous les runs au même endroit"
      visual: "runs"
      text: "Le tableau de bord liste les runs de tous vos projets avec leur état : en file, en cours, terminé, en échec, annulé ou perdu."
    - title: "Les questions arrivent à une personne"
      visual: "ask"
      text: "Quand un run a besoin d'une décision, il la demande et s'arrête. Votre réponse lance un nouveau run qui repart de là."
    - title: "Un conteneur par run"
      visual: "boxes"
      text: "Chaque run travaille à part des autres : un conteneur Docker sur un poste, un pod avec du TLS mutuel et une politique réseau sur un cluster."
steps:
  title: "Comment ça marche"
  items:
    - title: "Installer la suite"
      text: "Une commande télécharge les images et démarre le tableau de bord et l'opérateur sur votre ordinateur."
    - title: "Confier le travail"
      text: "Lancez un run depuis le tableau de bord, sur un item (une unité de travail d'un de vos projets)."
    - title: "Décider et relire"
      text: "Répondez aux questions qui vous attendent. Le run reprend, et vous relisez ce qu'il a produit."
method:
  title: "La façon de travailler recommandée : openspec-tdd"
  intro: "openspec-tdd fait suivre à chaque changement un chemin court et contrôlé. Vous l'écrivez avant que quiconque le code, un regard neuf le relit, une personne l'accepte, et le code se construit en commençant par les tests. L'image des runs embarque ses workflows AWF, et ses commandes /flow les pilotent depuis Claude Code."
  phases:
    - title: "Explorer l'idée"
      text: "Mûrissez-la avec le code sous les yeux. Des relecteurs Elephant Goldfish Model (EGM), des agents neufs qui n'ont rien de votre contexte, la mettent à l'épreuve, et la direction retenue devient une note de cadrage."
    - title: "Proposer le changement"
      text: "Un agent rédige le change OpenSpec (proposition, conception, spécifications et tâches) dans son propre worktree git. Des contrôles vérifient son périmètre, la validation stricte, les deltas de spécifications et la Definition of Done avant le commit."
    - title: "Relire avec un regard neuf"
      text: "Sept relecteurs EGM, chacun en lecture seule, lisent le change. Leurs points bloquants vous reviennent, et vous tranchez chaque remarque avant l'étape suivante."
    - title: "L'accepter vous-même"
      text: "Votre acceptation est consignée avec votre nom, la date et une empreinte de la Definition of Done, et le change rejoint main sans être poussé. Aucun agent n'intervient."
    - title: "Le construire test d'abord"
      text: "Chaque tranche de code passe par RED (un test qui échoue), GREEN (le code qui le fait passer) et une relecture, dans le worktree du change. Plusieurs changes peuvent avancer en parallèle."
    - title: "Archiver ce qui est fait"
      text: "Une fois toutes les tâches cochées, les deltas rejoignent les spécifications principales, la Definition of Done se rejoue, et le change est archivé."
  note: "Vous seul pouvez lever un contrôle, avec une raison, pour 30 jours au plus."
  link: "Voir openspec-tdd sur GitHub"
packs:
  title: "Prêt dès le premier run"
  intro: "L'image des runs embarque deux packs de workflows AWF, pour qu'un premier run applique déjà un change."
  items:
    - name: "openspec-tdd"
      url: "https://github.com/gplanchat/awf-workflow-openspec-tdd"
      text: "La façon de travailler décrite plus haut, de la proposition OpenSpec jusqu'au code, avec une relecture EGM de la conception et un test avant chaque morceau de code."
    - name: "factory"
      url: ""
      text: "Applique plusieurs changes OpenSpec en parallèle, un worktree git par change, les fusionne un par un et écrit un rapport JSON."
try:
  title: "Essayer en une commande"
  intro: "Sur un ordinateur avec Docker et Compose v2. Rien à cloner, aucune forge à préparer : le script télécharge les images et démarre la suite dans le dossier .susan de votre dossier personnel. Choisissez votre système."
  copy: "Copier"
  copied: "Copié"
  tabsLabel: "Variantes d'installation"
  variants:
    - id: "linux"
      label: "Linux"
      note: "Avec Docker Engine et Compose v2. Chaque conteneur de run tourne sans capacités Linux et sans élévation de privilèges."
      commands:
        - "curl -fsSL SITE/install.sh | sh"
      outputs:
        - "Susan is running on http://localhost:8090"
    - id: "macos"
      label: "macOS"
      note: "Avec Docker Desktop et Compose v2."
      commands:
        - "curl -fsSL SITE/install.sh | sh"
      outputs:
        - "Susan is running on http://localhost:8090"
    - id: "windows"
      label: "Windows (WSL2)"
      note: "Dans une distribution Ubuntu de WSL2 (`wsl --install -d Ubuntu`), avec Docker Engine installé dedans plutôt que Docker Desktop. Lancez la commande dans le terminal Ubuntu. Pas encore essayé sous WSL2."
      commands:
        - "curl -fsSL SITE/install.sh | sh"
      outputs:
        - "Susan is running on http://localhost:8090"
    - id: "source"
      label: "Depuis les sources"
      needsRepo: true
      note: "Construit les trois images depuis un clone du dépôt au lieu de les télécharger."
      commands:
        - "git clone REPO susan && cd susan"
        - "docker compose up --build -d"
      outputs: []
  next: "Ouvrez `http://localhost:8090` pour suivre vos runs. L'opérateur démarre chaque run dans un conteneur par la socket Docker de votre ordinateur. [Lisez le script](/install.sh) avant de le lancer, et voyez le [guide du poste unique](setups/workstation/) pour chaque réglage et pour retirer la suite."
commands:
  title: "Piloter la suite depuis votre terminal"
  text: "`susan` demande un run au tableau de bord et le suit jusqu'à sa fin. Sur un homelab, `nexusadm`, `nexusctl` et `nexushelm` administrent le cluster par des accès à durée limitée que vous accordez dans une fenêtre de confirmation."
  link: "Parcourir la référence des commandes"
setups:
  title: "Une suite pour toutes les équipes"
  intro: "Commencez seul sur votre ordinateur, puis partagez un homelab avec votre équipe. Les deux configurations font tourner le même tableau de bord, le même opérateur et les mêmes workflows ; seul change le moteur qui lance chaque run."
data:
  title: "Ce qui reste chez vous"
  rows:
    - what: "Vos dépôts"
      kind: "stay"
      where: "Sur votre forge Git"
    - what: "Vos secrets et les journaux des runs"
      kind: "stay"
      where: "Sur les machines qui font tourner Susan"
    - what: "Les consignes et les extraits de code que lit un agent"
      kind: "leave"
      where: "Envoyés au fournisseur du modèle d'IA que vous configurez, quand c'est un modèle cloud"
faq:
  title: "Questions"
  items:
    - q: "De quoi ai-je besoin pour essayer ?"
      a: "Docker avec Compose v2, curl, et le port 8090 libre sur `127.0.0.1`. La forge est facultative : branchez une forge Forgejo ou Gitea pour suivre les pull requests."
    - q: "Susan fournit-elle un modèle d'IA ?"
      a: "Non. Les workflows appellent l'agent et le modèle que vous configurez. Avec un modèle cloud, les consignes et les extraits de code que lit l'agent partent chez le fournisseur de ce modèle."
    - q: "Est-ce que ça marche avec mon langage ?"
      a: "Les workflows factory lancent les commandes de test que vous écrivez dans `.awf/factory.json`. Tout langage dont l'outil de test écrit un rapport JUnit convient."
    - q: "Que se passe-t-il quand mon ordinateur redémarre ?"
      a: "Docker relance le tableau de bord et l'opérateur. Les runs, la base du tableau de bord et les clés restent dans des volumes Docker. Un run dont le conteneur a disparu passe à `lost`."
    - q: "Comment la retirer ?"
      a: "Dans le dossier `.susan` de votre dossier personnel, lancez `docker compose down -v`, puis supprimez le dossier. Les runs encore en cours gardent leurs conteneurs : retirez-les d'abord."
    - q: "Toute mon équipe peut-elle l'utiliser ?"
      a: "Sur un poste, le tableau de bord n'écoute que sur `127.0.0.1`. La configuration homelab, un cluster MicroK8s partagé par une équipe, arrive bientôt."
    - q: "Et si notre équipe dépasse un homelab ?"
      a: "Susan couvre un poste unique et un homelab de quelques machines. Au-delà, une plateforme gérée d'un fournisseur cloud convient mieux."
    - q: "Le tableau de bord est-il en anglais ?"
      a: "Pas encore : l'interface du tableau de bord est en français aujourd'hui. Ce site existe en anglais et en français."
    - q: "Est-ce gratuit ?"
      a: "Oui. Susan est publiée sous licence Apache 2.0. Elle exécute les workflows avec [AWF](https://github.com/awf-project/cli), un projet distinct publié sous sa propre licence."
    - q: "Quelqu'un peut-il l'exploiter pour nous ?"
      a: "Oui, en France. Voyez [Exploité pour vous](offer/)."
final:
  title: "Démarrez votre usine logicielle IA aujourd'hui"
  text: "Gratuit, sous licence Apache 2.0. Commencez sur votre ordinateur, et faites entrer votre équipe quand elle est prête."
---
