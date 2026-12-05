---
title: "Your AI software factory, on the machines you choose"
titleAccent: "AI software factory"
description: "Susan is an AI software factory under the Apache License 2.0. Development agents work on your code in containers, one dashboard shows every run, and a person of your team makes the decisions."
lead: "Hand your changes to development agents and keep the decisions in your hands. Susan starts each workflow in its own container, follows every run (one execution of a workflow) in one dashboard, and stops to ask a person of your team when a choice comes up. It runs on your own computer today, and soon on the homelab your team shares."
ctaPrimary: "Try it on your workstation"
ctaHomelab: "or on your homelab"
proof: "AI software factory · Under Apache 2.0, code not published yet"
runviz:
  queued: "queued"
  running: "running"
  asked: "question asked"
  completed: "completed"
  inbox: "Waiting for you"
  question: "Which branch should the change go to?"
  answer: "Answer"
  given: "main"
  caption: "A run of the ask workflow asks its question and stops. You answer in the dashboard, and a second run picks up from your answer."
tagline: "The agents do the work. Your team makes the decisions."
problem:
  title: "One agent in a terminal is not a factory"
  before:
    label: "One agent in your terminal"
    items:
      - "It stops as soon as you close the terminal or your laptop goes to sleep."
      - "Its question waits in a window nobody is looking at."
      - "Afterwards, nobody can tell what it did or what it cost in tokens."
  after:
    label: "The same work in Susan"
    items:
      - "Each run lives in its own container, independent of your terminal."
      - "Its question appears in the “Waiting for you” view, and the run resumes as soon as you answer."
      - "Every run keeps its outcome and the tokens it used, model by model."
benefits:
  title: "What your team gains"
  items:
    - title: "A production line for your changes"
      visual: "line"
      text: "Hand over OpenSpec changes (a written proposal, design and task list). The factory workflows apply several in parallel, one git worktree each, write the test before the code of every task, then merge them one at a time and run your end to end test."
    - title: "Every run in one place"
      visual: "runs"
      text: "The dashboard lists the runs of all your projects with their state: queued, running, completed, failed, cancelled or lost."
    - title: "Questions reach a person"
      visual: "ask"
      text: "When a run needs a decision, it asks and stops. Your answer starts a new run that picks up from there."
    - title: "One container per run"
      visual: "boxes"
      text: "Each run works apart from the others: a Docker container on a workstation, a pod with mutual TLS and a network policy on a cluster."
steps:
  title: "How it works"
  items:
    - title: "Install the suite"
      text: "One command pulls the images and starts the dashboard and the operator on your computer."
    - title: "Hand over the work"
      text: "Start a run from the dashboard, on an item (a unit of work of one of your projects)."
    - title: "Decide and review"
      text: "Answer the questions waiting for you. The run resumes, and you review what it produced."
method:
  title: "The recommended way to work: openspec-tdd"
  intro: "openspec-tdd takes each change along a short, checked path. You write it down before anyone codes it, fresh eyes review it, a person accepts it, and the code is built test first. The run image ships its AWF workflows, and its /flow commands drive them from Claude Code."
  phases:
    - title: "Explore the idea"
      text: "Think it through with the code at hand. Elephant Goldfish Model (EGM) reviewers, fresh agents who hold none of your context, challenge it, and the agreed direction becomes a brief."
    - title: "Propose the change"
      text: "An agent drafts the OpenSpec change (proposal, design, specs and tasks) in its own git worktree. Gates check its scope, strict validation, spec deltas and Definition of Done before the commit."
    - title: "Review with fresh eyes"
      text: "Seven EGM reviewers, each with read-only tools, read the change. Their Blockers come to you, and you settle each finding before the next step."
    - title: "Accept it yourself"
      text: "Your acceptance is recorded with your name, the date and a fingerprint of the Definition of Done, and the change merges into main without being pushed. No agent takes part."
    - title: "Build it test first"
      text: "Each slice of code goes through RED (a failing test), GREEN (the code that makes it pass) and a review, in the worktree of the change. Several changes can run in parallel."
    - title: "Archive what is done"
      text: "Once every task is checked, the deltas join the main specs, the Definition of Done runs again, and the change is archived."
  note: "Only you can waive a gate, with a reason, for 30 days at most."
  link: "Read openspec-tdd on GitHub"
packs:
  title: "Ready from the first run"
  intro: "The run image ships two packs of AWF workflows, so your first run can already apply a change."
  items:
    - name: "openspec-tdd"
      url: "https://github.com/gplanchat/awf-workflow-openspec-tdd"
      text: "The recommended way of working described above: from the OpenSpec proposal to the code, with an EGM review of the design and a test before each piece of code."
    - name: "factory"
      url: ""
      text: "Applies several OpenSpec changes in parallel, one git worktree per change, merges them one at a time and writes a JSON report."
try:
  title: "Try it in one command"
  intro: "On a computer with Docker and Compose v2. Nothing to clone and no forge to set up: the script pulls the images and starts the suite in the .susan folder of your home directory. Pick your system."
  copy: "Copy"
  copied: "Copied"
  tabsLabel: "Install variants"
  variants:
    - id: "linux"
      label: "Linux"
      note: "With Docker Engine and Compose v2. Each run container runs without Linux capabilities and without privilege escalation."
      commands:
        - "curl -fsSL SITE/install.sh | sh"
      outputs:
        - "Susan is running on http://localhost:8090"
    - id: "macos"
      label: "macOS"
      note: "With Docker Desktop and Compose v2."
      commands:
        - "curl -fsSL SITE/install.sh | sh"
      outputs:
        - "Susan is running on http://localhost:8090"
    - id: "windows"
      label: "Windows (WSL2)"
      note: "In an Ubuntu distribution of WSL2 (`wsl --install -d Ubuntu`), with Docker Engine installed inside it instead of Docker Desktop. Run the command in the Ubuntu terminal. Not tested on WSL2 yet."
      commands:
        - "curl -fsSL SITE/install.sh | sh"
      outputs:
        - "Susan is running on http://localhost:8090"
    - id: "source"
      label: "From the sources"
      needsRepo: true
      note: "Builds the three images from a clone of the repository instead of pulling them."
      commands:
        - "git clone REPO susan && cd susan"
        - "docker compose up --build -d"
      outputs: []
  next: "Open `http://localhost:8090` to follow your runs. The operator starts each run in a container through the Docker socket of your computer. [Read the script](/install.sh) before you run it, and see the [workstation guide](setups/workstation/) for every setting and to remove the suite."
commands:
  title: "Drive the suite from your terminal"
  text: "`susan` submits a run to the dashboard and follows it to its end. On a homelab, `nexusadm`, `nexusctl` and `nexushelm` administer the cluster through time-limited accesses that you grant in a confirmation window."
  link: "Browse the command reference"
setups:
  title: "One suite for every team"
  intro: "Start alone on your computer, then share a homelab with your team. Both setups run the same dashboard, the same operator and the same workflows; only the engine that starts each run changes."
data:
  title: "What stays with you"
  rows:
    - what: "Your repositories"
      kind: "stay"
      where: "On your Git forge"
    - what: "Your secrets and the run logs"
      kind: "stay"
      where: "On the machines that run Susan"
    - what: "Prompts and the code excerpts an agent reads"
      kind: "leave"
      where: "Sent to the provider of the AI model you configure, when it is a cloud model"
faq:
  title: "Questions"
  items:
    - q: "What do I need to try it?"
      a: "Docker with Compose v2, curl, and port 8090 free on `127.0.0.1`. A forge is optional: connect a Forgejo or Gitea forge to follow pull requests."
    - q: "Does Susan include an AI model?"
      a: "No. The workflows call the agent and the model you configure. With a cloud model, the prompts and the code excerpts the agent reads go to that model's provider."
    - q: "Does it work with my language?"
      a: "The factory workflows run the test commands you write in `.awf/factory.json`. Any language whose test runner writes a JUnit report fits."
    - q: "What happens when my computer restarts?"
      a: "Docker starts the dashboard and the operator again. Runs, the dashboard database and the keys are kept in Docker volumes. A run whose container disappeared ends as `lost`."
    - q: "How do I remove it?"
      a: "In the `.susan` folder of your home directory, run `docker compose down -v`, then delete the folder. Runs still in progress keep their containers: remove them first."
    - q: "Can my whole team use it?"
      a: "On a workstation, the dashboard listens on `127.0.0.1` only. The homelab setup, a MicroK8s cluster shared by a team, is coming soon."
    - q: "What if we outgrow a homelab?"
      a: "Susan covers one workstation and a homelab of a few machines. Beyond that, a managed platform from a cloud provider fits better."
    - q: "Is the dashboard in English?"
      a: "Not yet: the dashboard interface is in French today. This site is in English and French."
    - q: "Is it free?"
      a: "Yes. Susan is released under the Apache License 2.0. It runs workflows with [AWF](https://github.com/awf-project/cli), a separate project published under its own license."
    - q: "Can someone operate it for us?"
      a: "Yes, in France. See [Operated for you](offer/)."
final:
  title: "Start your AI software factory today"
  text: "Free, under the Apache License 2.0. Start on your own computer, and bring your team in when it is ready."
---
