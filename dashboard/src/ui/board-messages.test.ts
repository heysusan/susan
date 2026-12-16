import { describe, expect, it } from 'vitest';
import type { BacklogItem, GateEvent, LastMerge } from '../domain/backlog';
import { COLUMNS, type ActionOffer, type DisabledReason } from '../domain/board';
import {
  advancePending,
  NOT_AN_ACCEPTOR,
  toolingChanged,
  answerNotRecorded,
  answerRequired,
  boardReadFailure,
  CORRECTIONS_REQUIRED,
  disabledReason,
  EMPTY_COLUMN,
  failureLine,
  formatEstimate,
  launchNotStarted,
  mergeCause,
  NO_ESTIMATE,
  NOTHING_TO_MERGE,
  progressReason,
  RESOLVE_HINT,
  reviewLine,
  RUN_ACTIVE,
  stageLine,
} from './board-messages';

const item = (over: Partial<BacklogItem> = {}): BacklogItem => ({
  id: 'i1',
  type: 'Task',
  title: 'Export CSV des runs',
  description: '',
  priority: 'P2',
  project: 'susan',
  change: 'export-csv',
  status: 'done',
  blocked: false,
  runs: [],
  progress: null,
  ...over,
});

const archive = (reason: DisabledReason, openTasks = 0): ActionOffer => ({ action: 'archive', primary: true, enabled: false, reason, openTasks });

describe('Empty column', () => {
  it('has a message for each of the seven columns', () => {
    expect(Object.keys(EMPTY_COLUMN).sort()).toEqual([...COLUMNS].sort());
    for (const column of COLUMNS) {
      expect(EMPTY_COLUMN[column].length).toBeGreaterThan(0);
    }
  });

  it('says that an accepted change appears in « Prêt » once you confirm it with « Prêt »', () => {
    expect(EMPTY_COLUMN.ready).toContain('« Prêt »');
  });
});

describe('Disabled actions say why', () => {
  it('reads « 1 tâche encore ouverte » for one open task at delivery', () => {
    expect(disabledReason('open-tasks', archive('open-tasks', 1), item())).toContain('1 tâche encore ouverte');
  });

  it('reads « 3 tâches encore ouvertes » for several open tasks at delivery', () => {
    expect(disabledReason('open-tasks', archive('open-tasks', 3), item())).toContain('3 tâches encore ouvertes');
  });

  it('names tasks.md when no numbered task was read', () => {
    expect(disabledReason('no-tasks', archive('no-tasks'), item())).toContain('tasks.md');
  });

  it('names the drafting branch left after the merge', () => {
    expect(disabledReason('drafting-branch-left', archive('drafting-branch-left'), item())).toContain('docs/propose-export-csv');
  });

  it('names the action of the offer when tasks are open', () => {
    const sync: ActionOffer = { action: 'sync', primary: false, enabled: false, reason: 'open-tasks', openTasks: 1 };
    expect(disabledReason('open-tasks', sync, item())).toContain('« Mettre à jour les spécifications »');
  });

  it('says to merge a drafting branch that holds a sync before deleting it', () => {
    const text = disabledReason('drafting-branch-left', archive('drafting-branch-left'), item());
    expect(text).toContain('fusionnez-la');
    expect(text).toContain('supprimez-la');
  });

  it('reads « 12 / 12 », names « Tout réaliser » and no pull request when every task is done before the apply', () => {
    const progress = {
      known: true,
      draftingBranch: false,
      accepted: 'main',
      archived: 'none',
      tasks: { done: 12, total: 12 },
      draftingBranchUrl: null,
      changeBranch: null,
      changeBranchUrl: null,
      review: null,
    } as const;
    const apply: ActionOffer = { action: 'apply', primary: true, enabled: false, reason: 'all-tasks-done', openTasks: 0 };
    const message = disabledReason('all-tasks-done', apply, item({ status: 'ready', progress }));
    expect(message).toContain('12 / 12');
    expect(message).toContain('« Tout réaliser »');
    expect(message).not.toContain('pull request');
    // all-tasks-done holds only without a build branch: the card offers no « Fusionner » to point to.
    expect(message).not.toContain('« Fusionner »');
  });
});

describe('Review on a card', () => {
  it('reads « Relecture : 1 bloquant · 26 non bloquants · 23 détails » for 1, 26 and 23 findings (Review waiting for a decision)', () => {
    expect(reviewLine({ blocking: 1, nonBlocking: 26, nitpick: 23 })).toBe('Relecture : 1 bloquant · 26 non bloquants · 23 détails');
  });

  it('reads « Relecture : 0 bloquant · 1 non bloquant · 0 détail » for 0, 1 and 0 findings (No finding of a severity)', () => {
    expect(reviewLine({ blocking: 0, nonBlocking: 1, nitpick: 0 })).toBe('Relecture : 0 bloquant · 1 non bloquant · 0 détail');
  });
});

describe('Card with an unknown progress', () => {
  it('names nexusadm project create and NEXUS_PROJECTS for an untracked project', () => {
    const message = progressReason('untracked-project', item({ status: 'backlog' }));
    expect(message).toContain('nexusadm project create');
    expect(message).toContain('--repository');
    expect(message).toContain('NEXUS_PROJECTS');
  });
});

describe('Cause of a failed merge on its card', () => {
  const merge = (outcome: LastMerge['outcome'], forgeStatus: number | null = null): LastMerge => ({ run: 'run-m', branch: 'feat/export-csv', outcome, forgeStatus });
  const FAILED: readonly NonNullable<LastMerge['outcome']>[] = ['conflict', 'tests_failed', 'branch_moved', 'main_moved', 'forge_refused', 'run_failed'];

  it('reads « main a avancé pendant la vérification » for main_moved and says to click « Fusionner » again (Main moved during the check)', () => {
    const message = mergeCause(merge('main_moved'));
    expect(message).toContain('main a avancé pendant la vérification');
    expect(message).toContain('« Fusionner »');
  });

  it('says for every failed outcome that nothing was merged and names « Fusionner » as the next action', () => {
    for (const outcome of FAILED) {
      const message = mergeCause(merge(outcome, outcome === 'forge_refused' ? 405 : null));
      expect(message, outcome).toMatch(/rien n'a été fusionné/i);
      expect(message, outcome).toContain('« Fusionner »');
    }
  });

  it('gives one message per failed outcome', () => {
    const messages = FAILED.map((o) => mergeCause(merge(o, o === 'forge_refused' ? 405 : null)));
    expect(new Set(messages).size).toBe(FAILED.length);
  });

  it('says that the merge stopped on a conflict with main (Merge stopped on a conflict)', () => {
    const message = mergeCause(merge('conflict'));
    expect(message).toContain('conflit');
    expect(message).toContain('main');
  });

  it('names the refusal of the forge, the status 405 and the setting of fast-forward merges (Fast-forward disabled on the repository)', () => {
    const message = mergeCause(merge('forge_refused', 405));
    expect(message).toContain('forge');
    expect(message).toContain('405');
    expect(message).toMatch(/fast-forward|avance rapide/i);
  });

  it('gives no cause for a merged branch nor for a merge run without recorded end', () => {
    expect(mergeCause(merge('merged'))).toBeNull();
    expect(mergeCause(merge(null))).toBeNull();
  });

  it('says that no branch waits for a merge and to reload the page on 409 nothing_to_merge', () => {
    expect(NOTHING_TO_MERGE).toMatch(/fusion/i);
    expect(NOTHING_TO_MERGE).toContain('Rechargez la page');
  });
});

describe('Stage lines name « Fusionner »', () => {
  const applied: BacklogItem = item({
    status: 'in-progress',
    progress: {
      known: true, draftingBranch: false, accepted: 'main', archived: 'none', tasks: { done: 12, total: 12 },
      draftingBranchUrl: null, changeBranch: 'feat/export-csv', changeBranchUrl: 'https://forge/feat/export-csv', review: null,
    },
  });

  it('says to click « Fusionner » for the acceptance, the archive and the build branch to merge', () => {
    expect(stageLine('accepted-on-branch', item({ status: 'backlog' }))).toContain('« Fusionner »');
    expect(stageLine('archive-to-merge', item())).toContain('« Fusionner »');
    expect(stageLine('pull-request-to-open', applied)).toContain('« Fusionner »');
  });
});

describe('No message names git pull', () => {
  it('reads no git pull in the stage lines, the merge causes and the refusal of a merge', () => {
    const causes = (['conflict', 'tests_failed', 'branch_moved', 'main_moved', 'forge_refused', 'run_failed'] as const)
      .map((outcome) => mergeCause({ run: 'run-m', branch: 'feat/export-csv', outcome, forgeStatus: outcome === 'forge_refused' ? 405 : null }) ?? '');
    const messages = [
      stageLine('accepted-on-branch', item({ status: 'backlog' })),
      stageLine('accepted', item({ status: 'backlog', project: 'acme/web' })),
      stageLine('archive-to-merge', item()),
      stageLine('pull-request-to-open', item()),
      ...causes,
      NOTHING_TO_MERGE,
    ];
    for (const message of messages) {
      expect(message).not.toContain('git pull');
    }
  });
});

describe('Applied change without pull request', () => {
  const applied = (changeBranch: string | null): BacklogItem =>
    item({
      status: 'in-progress',
      progress: {
        known: true, draftingBranch: false, accepted: 'main', archived: 'none', tasks: { done: 12, total: 12 },
        draftingBranchUrl: null, changeBranch, changeBranchUrl: changeBranch === null ? null : `https://forge/${changeBranch}`,
        review: null,
      },
    });

  it('names change/export-csv on the stage line of the pull request to open', () => {
    expect(stageLine('pull-request-to-open', applied('change/export-csv'))).toContain('change/export-csv');
  });

  it('names the branch of pack 0.11.0 that the API returns, not change/<change>', () => {
    const line = stageLine('pull-request-to-open', applied('feat/export-csv'));
    expect(line).toContain('feat/export-csv');
    expect(line).not.toContain('change/export-csv');
  });

  it('names no branch when the progress has none', () => {
    const line = stageLine('pull-request-to-open', applied(null));
    expect(line).not.toContain('/export-csv');
    expect(line).toContain('Toutes les tâches sont faites.');
  });
});

describe('Idea captured before pack 0.11', () => {
  it('names the accepted types and the page where the idea is captured again', () => {
    const draft: ActionOffer = { action: 'draft', primary: true, enabled: false, reason: 'untyped-name', openTasks: 0 };
    const message = disabledReason('untyped-name', draft, item({ status: 'backlog' }));
    expect(message).toContain('feat-');
    expect(message).toContain('Nouvelle idée');
  });
});

describe('Second launch refused', () => {
  it('says that no new run started', () => {
    expect(RUN_ACTIVE).toContain("Aucun nouveau run n'a démarré");
  });
});

describe('Messages of the board', () => {
  it('never reads « une erreur est survenue »', () => {
    const reasons: readonly DisabledReason[] = ['no-project', 'open-tasks', 'no-tasks', 'drafting-branch-left', 'all-tasks-done'];
    const messages = [
      NO_ESTIMATE,
      CORRECTIONS_REQUIRED,
      RUN_ACTIVE,
      ...Object.values(EMPTY_COLUMN),
      ...reasons.map((r) => disabledReason(r, archive(r, 1), item())),
      progressReason('untracked-project', item()),
      progressReason('forge-unavailable', item()),
      stageLine('accepted-on-branch', item()),
      stageLine('accepted', item()),
      stageLine('archive-to-merge', item()),
      stageLine('pull-request-to-open', item()),
      launchNotStarted('apply', null),
      launchNotStarted('apply', { title: 'Projet inconnu.', hint: 'Déclarez le projet.' }),
      boardReadFailure('unreachable'),
      boardReadFailure('rejected'),
    ];
    for (const message of messages) {
      expect(message.toLowerCase()).not.toContain('une erreur est survenue');
    }
  });
});

describe('Estimate of a launching action', () => {
  const spaced = (s: string): string => s.replace(/[\u202F\u00A0]/g, ' ');

  it('reads « Pas encore d\'estimation » without an estimate (Estimate unavailable)', () => {
    expect(formatEstimate(null)).toBe(NO_ESTIMATE);
    expect(NO_ESTIMATE).toBe("Pas encore d'estimation");
  });

  it('reads « Pas encore d\'estimation » with no past run (No history)', () => {
    expect(formatEstimate({ runs: 0, median: null })).toBe("Pas encore d'estimation");
  });

  it('writes the median amount and tokens followed by « estimation » (Estimate known)', () => {
    expect(spaced(formatEstimate({ runs: 3, median: { totalMicros: 500000, tokens: 182000 } }))).toBe('0,50 € · 182 k jetons · estimation');
  });
});

describe('The cause of a failed run on a card', () => {
  it('names the failed step and the summary', () => {
    expect(failureLine('failed', { step: 'apply', reason: null, summary: 'ValueError: no tasks' })).toBe("En échec à l'étape apply : ValueError: no tasks");
  });

  it('names a failure outside awf by its reason, and a lost run by its status', () => {
    expect(failureLine('failed', { step: null, reason: 'WorkspaceCloneFailed', summary: 'git clone failed' })).toBe('En échec au clonage du dépôt : git clone failed');
    expect(failureLine('lost', { step: null, reason: 'BranchPushRejected', summary: null })).toBe("Perdu à l'envoi de la branche");
  });

  it('keeps the status alone for an unknown reason without step, and the step alone without summary', () => {
    expect(failureLine('failed', { step: null, reason: 'Other', summary: 'disk full' })).toBe('En échec : disk full');
    expect(failureLine('failed', { step: 'test', reason: null, summary: null })).toBe("En échec à l'étape test");
  });
});

describe('Answer from the discussion panel', () => {
  it('names the question in the text of an empty answer (Empty answer)', () => {
    expect(answerRequired('Pour quel public ?')).toBe("Répondez à « Pour quel public ? » avant d'envoyer.");
  });

  it('names the question and says the server does not answer for an unreachable server (Answer fails)', () => {
    expect(answerNotRecorded('Pour quel public ?', 'unreachable')).toBe(
      "Votre réponse à « Pour quel public ? » n'est pas enregistrée : le serveur du tableau de bord ne répond pas. Votre réponse reste dans le formulaire ; vérifiez que le serveur tourne, puis envoyez de nouveau.",
    );
  });

  it('names the question and says the server refused the answer for a rejected answer (Answer fails)', () => {
    expect(answerNotRecorded('Pour quel public ?', 'rejected')).toBe(
      "Votre réponse à « Pour quel public ? » n'est pas enregistrée : le serveur a refusé la réponse. Rechargez la page, la question a peut-être changé ; votre réponse reste dans le formulaire.",
    );
  });
});

describe('Revision of a change', () => {
  it('names the single Blocker of the review in the hint of an optional field (Blockers to resolve)', () => {
    expect(RESOLVE_HINT(1)).toBe(
      'Laissez le champ vide pour corriger le 1 bloquant de la relecture, ou écrivez les corrections à faire à sa place.',
    );
  });

  it('names the Blockers of the review in the plural above 1 (Blockers to resolve)', () => {
    expect(RESOLVE_HINT(2)).toBe(
      'Laissez le champ vide pour corriger les 2 bloquants de la relecture, ou écrivez les corrections à faire à leur place.',
    );
  });
});

describe('Gate of a gated project on its card', () => {
  const TOOLING = '.awf/workflows/merge-change.yaml';
  /** The phrase every new message of the gate uses to say that main did not move. */
  const MAIN_STILL = /main n'a pas bougé/;
  const merge = (outcome: LastMerge['outcome'], commit: string | null = 'm1'): LastMerge =>
    ({ run: 'run-m', branch: 'change/export-csv', outcome, forgeStatus: null, commit, after: null }) as LastMerge;
  const at = new Date('2026-12-16T10:00:00Z');
  const refused = (code: string, paths?: readonly string[]): GateEvent =>
    ({ type: 'verification_refused', at, branch: 'change/export-csv', code, ...(paths === undefined ? {} : { paths }) }) as GateEvent;
  const failed = (cause: string): GateEvent => ({ type: 'verification_failed', at, branch: 'change/export-csv', cause }) as GateEvent;

  it('says that the branch changes the tooling of the factory, that no verification ran and main did not move, and to drop the change from the branch then click « Fusionner » (Tooling paths changed)', () => {
    const message = toolingChanged('change/export-csv');
    expect(message).toContain('change/export-csv');
    expect(message).toMatch(/outillage/i);
    expect(message).toMatch(/aucune vérification/i);
    expect(message).toMatch(MAIN_STILL);
    expect(message).toContain('« Fusionner »');
  });

  it('says that your account cannot move main, that no verification started, and to ask for NEXUS_DASHBOARD_ACCEPTORS (Merge posted by a non-acceptor)', () => {
    expect(NOT_AN_ACCEPTOR).toMatch(/votre compte/i);
    expect(NOT_AN_ACCEPTOR).toContain('main');
    expect(NOT_AN_ACCEPTOR).toMatch(/aucune vérification/i);
    expect(NOT_AN_ACCEPTOR).toMatch(/administrat/i);
    expect(NOT_AN_ACCEPTOR).toContain('NEXUS_DASHBOARD_ACCEPTORS');
  });

  it('says after main_moved that the new verification did not start because the branch changes the tooling paths it names, to drop them, and « Fusionner » (New verification stopped on the tooling paths)', () => {
    const message = mergeCause(merge('main_moved'), refused('tooling_changed', [TOOLING]));
    expect(message).toMatch(/main a avancé/);
    expect(message).toContain(TOOLING);
    expect(message).toMatch(/outillage/i);
    expect(message).toMatch(/nouvelle vérification/i);
    expect(message).toContain('« Fusionner »');
    expect(message).not.toBe(mergeCause(merge('main_moved')));
  });

  it('says after main_moved that main moved during each of the last 4 verifications, that no new one started, and « Fusionner » (Limit of the verifications after main moved)', () => {
    const message = mergeCause(merge('main_moved'), refused('reverification_limit'));
    expect(message).toMatch(/main a avancé/);
    expect(message).toContain('4 dernières vérifications');
    expect(message).toMatch(/aucune nouvelle vérification/i);
    expect(message).toContain('« Fusionner »');
  });

  it('says after main_moved that the branch got a commit after the verification, so that no new verification started, and to click « Fusionner » for its new head (refusal branch_moved of Cause of a failed merge on its card)', () => {
    const message = mergeCause(merge('main_moved'), refused('branch_moved'));
    expect(message).toMatch(/main a avancé/);
    expect(message).toContain('change/export-csv');
    expect(message).toMatch(/commit/);
    expect(message).toMatch(/aucune nouvelle vérification/i);
    expect(message).toContain('« Fusionner »');
  });

  it('says that the tree the tests ran on is not the merge of the branch and main, that main did not move, and « Fusionner » (Tree of the verification not the merge)', () => {
    const message = mergeCause(merge('run_failed'), failed('tree_mismatch'));
    expect(message).toMatch(/arbre/);
    expect(message).toMatch(/fusion de change\/export-csv et de main/);
    expect(message).toMatch(MAIN_STILL);
    expect(message).toContain('« Fusionner »');
  });

  it('says that the branch on the forge no longer holds the commit the verification pushed, that main did not move, and « Fusionner » to verify the new head (Branch moved after the verification)', () => {
    const message = mergeCause(merge('run_failed'), failed('branch_head'));
    expect(message).toContain('change/export-csv');
    expect(message).toMatch(/forge/);
    expect(message).toMatch(/commit/);
    expect(message).toMatch(MAIN_STILL);
    expect(message).toContain('« Fusionner »');
    expect(message).not.toBe(mergeCause(merge('run_failed')));
  });

  it('gives one message per refusal code and per failure cause', () => {
    const messages = [
      mergeCause(merge('main_moved'), refused('tooling_changed', [TOOLING])),
      mergeCause(merge('main_moved'), refused('reverification_limit')),
      mergeCause(merge('main_moved'), refused('branch_moved')),
      mergeCause(merge('run_failed'), failed('tree_mismatch')),
      mergeCause(merge('run_failed'), failed('branch_head')),
      toolingChanged('change/export-csv'),
      NOT_AN_ACCEPTOR,
    ];
    expect(new Set(messages).size).toBe(messages.length);
  });

  it('reads « Vérifié : avance de main en attente » with the commit, says that the forge or the gate account did not answer and main did not move, and names the Secret nexus-gate and its file on Solo (Advance waiting for the forge)', () => {
    const message = advancePending(merge('verified', 'm1'));
    expect(message).toContain('Vérifié : avance de main en attente');
    expect(message).toContain('m1');
    expect(message).toMatch(/forge/);
    expect(message).toMatch(/compte de la porte/);
    expect(message).toMatch(MAIN_STILL);
    expect(message).toMatch(/actualisation/);
    expect(message).toContain('Secret nexus-gate');
    expect(message).toContain('<NEXUS_CREDENTIALS_DIR>/nexus-gate-token');
    expect(message).toContain('Solo');
  });
});
