---
name: susan-ux
description: "UX rules of the Susan dashboard: the two personas it serves, the business vocabulary of its labels (backlog, board, workflow actions), how costs are shown, and the review checklist for a screen. Load before designing, writing, or reviewing any dashboard page, component, label, or flow, and before proposing an OpenSpec change that touches dashboard-ui. Pairs with the global skills web-component-design (components), ux-micro-patterns, accessibility-patterns, layout-composition, and error-messages (texts)."
---

# Susan dashboard UX

The dashboard is the place where you run a project without opening a chat with an agent. A chat stays possible, but no flow of the dashboard depends on one. This skill covers what a screen says and how it behaves. For how a component is built (Lit, Shadow DOM, Atomic Design, hexagonal adapters), load `web-component-design`. For the existing requirements (tokens, themes, 36 px targets, reduced motion, phone width), read `openspec/specs/dashboard-ui/spec.md`.

## 1. The two personas

Every screen serves both. When they conflict, the business reading comes first and the technical reading comes one click away.

| | Software professional | Business owner who builds their own tools |
|---|---|---|
| Who | Developer, tech lead, or QA in a software craftsmanship team whose roles are merging (one person specifies, tests, and reviews) | Owner of a small or mid-sized company, or a manager in a larger one, who already built a tool by vibe coding and saw it fall apart |
| Knows | Git, pull requests, TDD, OpenSpec, CI | Their business, what the tool must do, what a broken tool costs |
| Does not know | Nothing to hide from them, but they want speed | Branches, specs, workflows, tokens |
| Wants from the dashboard | See every step, jump to the branch or the PR, launch the next step without typing a command | Turn an idea into a working tool without the mess: a clear status, a clear cost, a question when a decision is theirs |
| Shared ground | Ideas go into a backlog, work is visible on a board, nothing ships without tests and a review, the cost is known before and after |

Both personas are hypotheses until interviews confirm them (`marketing/icp.md` of `heysusan/susan-dev`).

## 2. Vocabulary

Primary labels use business words. The technical name (status key, workflow, branch) goes in secondary text: a detail line, a tooltip, or the run page.

Everything in the repository is in English: code, identifiers, enum values, API codes, comments, docs. The only exception is text translated for the user (the French labels below). Never derive a key from a French label.

### Board columns

| Key | French label | Meaning |
|---|---|---|
| (item without change) | Idée | Captured, nothing drafted yet |
| `backlog` with a change | En conception | A change is drafted or under review, not accepted |
| `ready` | Prêt | Change accepted, a person confirmed it |
| `in-progress` | En cours | A run works on it |
| `awaiting-answer` | En attente de votre réponse | A run asked a question (same glyph and label as `REQUEST_STATUS.open` in `dashboard/src/ui/labels.ts`) |
| `in-review` | À relire | A pull request is open |
| `done` | Livré | Pull request merged |

`blocked` is a marker on the card, never a column. The control plane still uses French values today (`pret`, `en-cours`, `attend-reponse`, `en-revue`, `termine`, in `internal/projects/domain/status.go`); `dashboard-backlog` renames them to the keys above.

### Actions that launch a workflow

| Workflow | Button label |
|---|---|
| `flow-propose` | Rédiger le change |
| `flow-review` | Faire relire |
| `flow-resolve` | Traiter les remarques |
| `flow-accept` | Accepter |
| `flow-apply` | Avancer d'une étape |
| `flow-apply-many` | Tout réaliser |
| `flow-archive` | Archiver |
| `merge-change` | Fusionner |

A card shows only the actions that are valid in its column. Never show a disabled button without saying why next to it.

## 3. Actions that launch a run

- Launching a run writes and spends money. The button label names the result ("Rédiger le change"), never the mechanism ("Lancer flow-propose").
- Before the click, show the estimated cost: the median of past runs of the same workflow on this project. With no history, write "Pas encore d'estimation" and nothing else. Never invent a figure.
- After the click, the card moves to its new state at once and links to the run page.
- Every run can be cancelled from the card that launched it.
- Without authentication (no SSO), these actions exist only when the dashboard listens on 127.0.0.1.

## 4. Costs

- Every amount carries its unit and its source: `1,24 € · 182 k jetons · Sonnet 5.5`.
- Model cost and cluster cost are shown separately, then summed.
- The cluster cost is computed from what the run reserves (requested CPU and memory multiplied by duration). Say so in the detail line: "calculé sur les ressources réservées".
- An estimate is labelled as one ("estimation"). A measured amount is not.
- A budget gauge shows the amount spent, the cap, and the date the period ends. Colour follows `--pos-ok`, `--pos-warn`, `--pos-err`, always doubled by a figure.

## 5. Screen rules

- Status: glyph, colour, and label together. Colour is never the only signal (`labels.ts`).
- Colours, spacing, radii, and fonts come from the `--pos-*` tokens in `dashboard/positronic.css`. No raw colour value.
- One primary action per card or panel. Other actions go in secondary style.
- Empty states say what to do next ("Aucune idée. Notez la première ci-dessus.").
- A question from a run is answered where it appears (card, run page, "À traiter"), never only on one page.
- Texts shown to the user follow the `error-messages` skill for failures: what happened, why, what to do. Never "Une erreur est survenue" alone.
- No OpenSpec, AWF, or Kubernetes term in a primary label. A term that must appear is defined in half a sentence on first use on the page.

## 6. Review checklist

1. Can the business owner understand each primary label without knowing Git or OpenSpec?
2. Can the professional reach the branch, PR, run, and workflow in one click?
3. Does every launching action name its result, show an estimate or say there is none, and allow cancelling?
4. Does every amount carry its unit and source, and is every estimate labelled?
5. Is every status readable without colour?
6. Are only `--pos-*` tokens used?
7. Does every empty state and failure say what to do next?
8. Does the screen work at phone width, with 36 px targets and reduced motion?
