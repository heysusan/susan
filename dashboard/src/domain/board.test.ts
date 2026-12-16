import { readFileSync } from 'node:fs';
import type { BacklogItem, ItemStatus, LastRun } from './backlog';
import {
  archiveStageOf,
  cardOffers,
  columnOf,
  COLUMNS,
  designStageOf,
  pullRequestToOpen,
  revisionOf,
  type ActionOffer,
  type ChangeProgress,
} from './board';

const known = (over: Partial<Extract<ChangeProgress, { known: true }>> = {}): ChangeProgress => ({
  known: true,
  draftingBranch: false,
  accepted: 'none',
  archived: 'none',
  tasks: null,
  draftingBranchUrl: null,
  changeBranch: null,
  changeBranchUrl: null,
  review: null,
  ...over,
});

const unknown: ChangeProgress = { known: false, reason: 'forge-unavailable' };

const item = (over: Partial<BacklogItem> = {}): BacklogItem => ({
  id: 'i1',
  type: 'Task',
  title: 'Export CSV des runs',
  description: '',
  priority: 'P2',
  project: 'susan',
  change: 'export-csv',
  status: 'backlog',
  blocked: false,
  runs: [],
  progress: known(),
  ...over,
});

const none: LastRun = { kind: 'none' };
const launched: LastRun = { kind: 'launched', id: 'r1' };
const running: LastRun = { kind: 'listed', id: 'r1', status: 'running' };
const pending: LastRun = { kind: 'listed', id: 'r1', status: 'pending' };
const completed: LastRun = { kind: 'listed', id: 'r1', status: 'completed' };
const local = { localWrites: true } as const;

const offer = (over: Partial<ActionOffer> & Pick<ActionOffer, 'action'>): ActionOffer => ({
  primary: true,
  enabled: true,
  reason: null,
  openTasks: 0,
  ...over,
});

describe('COLUMNS', () => {
  it('lists the seven columns in the order of the board (Columns of the board)', () => {
    expect(COLUMNS).toEqual(['idea', 'design', 'ready', 'in-progress', 'awaiting-answer', 'in-review', 'done']);
  });
});

describe('columnOf', () => {
  it.each<[ItemStatus, string]>([
    ['ready', 'ready'],
    ['in-progress', 'in-progress'],
    ['awaiting-answer', 'awaiting-answer'],
    ['in-review', 'in-review'],
    ['done', 'done'],
  ])('puts an item in %s in the column %s', (status, column) => {
    expect(columnOf(item({ status }), none)).toBe(column);
  });

  it('puts a backlog item without run nor drafted change in idea (Idea without a drafted change)', () => {
    expect(columnOf(item(), none)).toBe('idea');
  });

  it('puts a backlog item with a drafting branch in design (Drafted change)', () => {
    expect(columnOf(item({ progress: known({ draftingBranch: true }) }), none)).toBe('design');
  });

  it('puts a backlog item with an acceptance, an archive or a tasks.md in design', () => {
    expect(columnOf(item({ progress: known({ accepted: 'branch' }) }), none)).toBe('design');
    expect(columnOf(item({ progress: known({ archived: 'branch' }) }), none)).toBe('design');
    expect(columnOf(item({ progress: known({ tasks: { done: 0, total: 3 } }) }), none)).toBe('design');
  });

  it('puts a backlog item whose run was just launched in design', () => {
    expect(columnOf(item({ runs: ['r1'] }), launched)).toBe('design');
  });

  it('puts a backlog item with runs and an unknown progress in design (Unknown progress with runs)', () => {
    expect(columnOf(item({ runs: ['r1'], progress: unknown }), completed)).toBe('design');
  });

  it('puts a backlog item without run and an unknown progress in idea (Unknown progress without runs)', () => {
    expect(columnOf(item({ progress: { known: false, reason: 'untracked-project' } }), none)).toBe('idea');
  });

  it('puts a backlog item without progress in idea even with runs', () => {
    expect(columnOf(item({ runs: ['r1'], progress: null }), completed)).toBe('idea');
  });

  it('puts a ready item with a running run in in-progress', () => {
    expect(columnOf(item({ status: 'ready', runs: ['r1'] }), running)).toBe('in-progress');
  });

  it('keeps a blocked ready item in ready (Blocked item)', () => {
    expect(columnOf(item({ status: 'ready', blocked: true }), none)).toBe('ready');
  });
});

describe('designStageOf', () => {
  it('follows the acceptance (Accepted in a run)', () => {
    expect(designStageOf(known({ accepted: 'none' }))).toBe('draft');
    expect(designStageOf(known({ accepted: 'branch' }))).toBe('accepted-on-branch');
    expect(designStageOf(known({ accepted: 'main' }))).toBe('accepted');
  });

  it('gives no stage for an unknown progress', () => {
    expect(designStageOf(unknown)).toBeNull();
  });
});

describe('archiveStageOf', () => {
  it('follows the archive (Archived in a run)', () => {
    expect(archiveStageOf(known({ archived: 'none' }))).toBe('none');
    expect(archiveStageOf(known({ archived: 'branch' }))).toBe('to-merge');
    expect(archiveStageOf(known({ archived: 'main' }))).toBe('archived');
  });

  it('gives none for an unknown progress', () => {
    expect(archiveStageOf(unknown)).toBe('none');
  });
});

describe('pullRequestToOpen', () => {
  const applied = item({ status: 'in-progress', runs: ['r1'], progress: known({ accepted: 'main', tasks: { done: 12, total: 12 } }) });

  it('holds for an in-progress item without active run and every task done (All tasks applied in a run)', () => {
    expect(pullRequestToOpen(applied, completed)).toBe(true);
  });

  it('does not hold while tasks are open (Tasks still open)', () => {
    expect(pullRequestToOpen(item({ status: 'in-progress', progress: known({ tasks: { done: 5, total: 12 } }) }), completed)).toBe(false);
  });

  it('does not hold while the run is active', () => {
    expect(pullRequestToOpen(applied, running)).toBe(false);
  });
});

describe('cardOffers', () => {
  describe('unknown progress (Card with an unknown progress)', () => {
    it('offers nothing in idea', () => {
      expect(cardOffers(item({ progress: { known: false, reason: 'untracked-project' } }), none, local)).toEqual([]);
    });

    it('offers nothing in design', () => {
      expect(cardOffers(item({ runs: ['r1'], progress: unknown }), completed, local)).toEqual([]);
    });
  });

  describe('before the acceptance (Offers before the acceptance)', () => {
    it('offers draft, primary, in idea', () => {
      expect(cardOffers(item({ change: 'feat-export-csv' }), none, local)).toEqual([offer({ action: 'draft' })]);
    });

    it('disables draft with untyped-name for an idea whose change name has no type (Idea captured before pack 0.11)', () => {
      expect(cardOffers(item({ change: 'export-csv' }), none, local)).toEqual([
        offer({ action: 'draft', enabled: false, reason: 'untyped-name' }),
      ]);
    });

    it('offers accept on a drafted change whose name has no type (Change drafted before pack 0.11)', () => {
      expect(cardOffers(item({ change: 'export-csv', progress: known({ draftingBranch: true }) }), none, local)).toContainEqual(offer({ action: 'accept' }));
    });

    it('disables draft with no-project for an item without project (Item without project)', () => {
      expect(cardOffers(item({ project: null }), none, local)).toEqual([
        offer({ action: 'draft', enabled: false, reason: 'no-project' }),
      ]);
    });

    it('offers review, enabled and secondary, then accept, alone primary, then revise, at the draft stage (Review of a draft)', () => {
      expect(cardOffers(item({ progress: known({ draftingBranch: true }) }), none, local)).toEqual([
        offer({ action: 'review', primary: false }),
        offer({ action: 'accept' }),
        offer({ action: 'revise', primary: false }),
      ]);
    });

    it('enables review with no reason at the draft stage of export-csv (Review that cannot run on the cluster)', () => {
      const review = cardOffers(item({ change: 'export-csv', progress: known({ draftingBranch: true }) }), none, local).find((o) => o.action === 'review');
      expect(review).toEqual(offer({ action: 'review', primary: false }));
    });

    it('never disables review for an item without project (Disabled actions before the acceptance)', () => {
      expect(cardOffers(item({ project: null, progress: known({ draftingBranch: true }) }), none, local)).toContainEqual(
        offer({ action: 'review', primary: false }),
      );
    });

    it('offers merge alone, primary, while the acceptance waits for its merge (Offers before the acceptance)', () => {
      expect(cardOffers(item({ progress: known({ draftingBranch: true, accepted: 'branch' }) }), none, local)).toEqual([offer({ action: 'merge' })]);
    });

    it.each([launched, running, pending])('offers no review at the draft stage while the run is active (Offers before the acceptance)', (run) => {
      expect(cardOffers(item({ runs: ['r1'], progress: known({ draftingBranch: true }) }), run, local)).toEqual([]);
    });

    it('disables the offers of the draft stage with local-writes without local writes (Without local writes)', () => {
      expect(cardOffers(item({ progress: known({ draftingBranch: true }) }), none, { localWrites: false })).toEqual([
        offer({ action: 'review', primary: false, enabled: false, reason: 'local-writes' }),
        offer({ action: 'accept', enabled: false, reason: 'local-writes' }),
        offer({ action: 'revise', primary: false, enabled: false, reason: 'local-writes' }),
      ]);
    });

    it('offers confirm once accepted (Accepted on main)', () => {
      expect(cardOffers(item({ progress: known({ accepted: 'main' }) }), none, local)).toEqual([offer({ action: 'confirm' })]);
    });

    it('offers confirm for an owner/repo that no cluster project holds yet (Repository not yet a project)', () => {
      expect(cardOffers(item({ project: 'acme/api', progress: known({ accepted: 'main' }) }), none, local)).toEqual([offer({ action: 'confirm' })]);
    });

    it('offers confirm for an item of any project: the server validates the change in its repository', () => {
      expect(cardOffers(item({ project: 'gladia', progress: known({ accepted: 'main' }) }), none, local)).toEqual([offer({ action: 'confirm' })]);
      expect(cardOffers(item({ project: 'acme/web', progress: known({ accepted: 'main' }) }), none, local)).toEqual([offer({ action: 'confirm' })]);
    });
  });

  describe('after the acceptance (Offers after the acceptance)', () => {
    const accepted = (over: Partial<Extract<ChangeProgress, { known: true }>> = {}) => known({ accepted: 'main', ...over });

    it.each<ItemStatus>(['ready', 'in-progress'])('offers apply, primary, in %s without active run (Apply a ready change)', (status) => {
      expect(cardOffers(item({ status, progress: accepted() }), completed, local)).toEqual([offer({ action: 'apply' })]);
    });

    it.each<ItemStatus>(['ready', 'in-progress'])('disables apply with no-project in %s for an item without project', (status) => {
      expect(cardOffers(item({ status, project: null, progress: accepted() }), completed, local)).toEqual([
        offer({ action: 'apply', enabled: false, reason: 'no-project' }),
      ]);
    });

    it('disables apply with all-tasks-done in ready when every task is checked (Every task done before the apply)', () => {
      expect(cardOffers(item({ status: 'ready', progress: accepted({ tasks: { done: 12, total: 12 } }) }), none, local)).toEqual([
        offer({ action: 'apply', enabled: false, reason: 'all-tasks-done' }),
      ]);
    });

    it('offers merge alone, primary, in ready once every task is done on a build branch of the forge (All tasks done outside the board)', () => {
      const done = item({ status: 'ready', progress: accepted({ tasks: { done: 17, total: 17 }, changeBranch: 'feat/flow-runs-on-cluster' }) });
      expect(cardOffers(done, none, local)).toEqual([offer({ action: 'merge' })]);
    });

    it('gives no-project before all-tasks-done in ready', () => {
      const ready = item({ status: 'ready', project: null, progress: accepted({ tasks: { done: 12, total: 12 } }) });
      expect(cardOffers(ready, none, local)).toEqual([offer({ action: 'apply', enabled: false, reason: 'no-project' })]);
    });

    it('offers merge alone, primary, in in-progress once every task is applied on the build branch (All tasks applied in a run)', () => {
      const applied = item({ status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv' }) });
      expect(cardOffers(applied, completed, local)).toEqual([offer({ action: 'merge' })]);
      expect(pullRequestToOpen(applied, completed)).toBe(true);
    });

    it('disables merge with no-build-branch while the forge shows no build branch (Build branch not yet on the forge)', () => {
      const applied = item({ status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: { done: 12, total: 12 } }) });
      expect(cardOffers(applied, completed, local)).toEqual([offer({ action: 'merge', enabled: false, reason: 'no-build-branch' })]);
    });

    it('offers apply in in-progress while tasks are open (Tasks still open)', () => {
      const applying = item({ status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: { done: 5, total: 12 } }) });
      expect(cardOffers(applying, completed, local)).toEqual([offer({ action: 'apply' })]);
      expect(pullRequestToOpen(applying, completed)).toBe(false);
    });

    it('offers apply in in-progress when no tasks.md is read', () => {
      expect(cardOffers(item({ status: 'in-progress', runs: ['r1'], progress: accepted() }), completed, local)).toEqual([
        offer({ action: 'apply' }),
      ]);
    });

    it('gives no pull request to open while the run of an in-progress item is active', () => {
      const applied = item({ status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: { done: 12, total: 12 } }) });
      expect(pullRequestToOpen(applied, running)).toBe(false);
    });

    it('offers answer, primary and enabled, in awaiting-answer without active run (Question of a run)', () => {
      expect(cardOffers(item({ status: 'awaiting-answer', runs: ['r1'], progress: accepted() }), completed, local)).toEqual([
        offer({ action: 'answer' }),
      ]);
    });

    it('offers nothing in awaiting-answer while the last run is active (Active run)', () => {
      expect(cardOffers(item({ status: 'awaiting-answer', runs: ['r1'], progress: accepted() }), running, local)).toEqual([]);
    });

    it('disables answer with local-writes in awaiting-answer without local writes (Without local writes)', () => {
      const page = { localWrites: false };
      expect(cardOffers(item({ status: 'awaiting-answer', runs: ['r1'], progress: accepted() }), completed, page)).toEqual([
        offer({ action: 'answer', enabled: false, reason: 'local-writes' }),
      ]);
    });

    it('offers no launching action in in-review (Offers after the acceptance)', () => {
      expect(cardOffers(item({ status: 'in-review', progress: accepted() }), completed, local)).toEqual([]);
    });

    const reviewed = (tasks: { done: number; total: number }, lastMerge: BacklogItem['lastMerge']) =>
      item({ status: 'in-review', runs: ['r1'], lastMerge, progress: accepted({ tasks, changeBranch: 'change/export-csv' }) });
    const lastMerge = (outcome: NonNullable<BacklogItem['lastMerge']>['outcome']) => ({
      run: 'm1',
      branch: 'change/export-csv',
      outcome,
      forgeStatus: outcome === 'forge_refused' ? 405 : null,
    });

    it('offers merge, primary, in in-review with every task done and no last merge (Pull request opened by hand)', () => {
      expect(cardOffers(reviewed({ done: 12, total: 12 }, null), completed, local)).toEqual([offer({ action: 'merge' })]);
    });

    it('offers merge, primary, in in-review with every task done after a refused merge (Merge refused with the pull request open)', () => {
      expect(cardOffers(reviewed({ done: 12, total: 12 }, lastMerge('main_moved')), completed, local)).toEqual([offer({ action: 'merge' })]);
    });

    it.each(['branch_moved', 'forge_refused'] as const)('offers merge, primary, in in-review with every task done after the outcome %s', (outcome) => {
      expect(cardOffers(reviewed({ done: 12, total: 12 }, lastMerge(outcome)), completed, local)).toEqual([offer({ action: 'merge' })]);
    });

    it.each(['conflict', 'tests_failed', 'run_failed'] as const)(
      'offers merge, primary, in in-review with every task done after a retry ended %s (Retry ended on a conflict)',
      (outcome) => {
        expect(cardOffers(reviewed({ done: 12, total: 12 }, lastMerge(outcome)), completed, local)).toEqual([offer({ action: 'merge' })]);
      },
    );

    it('offers nothing in in-review while a task is open (Refused merge with open tasks)', () => {
      expect(cardOffers(reviewed({ done: 11, total: 12 }, lastMerge('main_moved')), completed, local)).toEqual([]);
    });

    it('offers nothing in in-review with an unknown progress', () => {
      expect(cardOffers(item({ status: 'in-review', runs: ['r1'], lastMerge: lastMerge('main_moved'), progress: unknown }), completed, local)).toEqual([]);
    });
  });

  describe('delivered change (Offers of a delivered change)', () => {
    const delivered = (over: Partial<Extract<ChangeProgress, { known: true }>>) =>
      item({ status: 'done', runs: ['r1'], progress: known({ accepted: 'main', ...over }) });

    it('offers sync, secondary, then archive, both enabled, once every task is checked', () => {
      expect(cardOffers(delivered({ tasks: { done: 12, total: 12 } }), completed, local)).toEqual([
        offer({ action: 'sync', primary: false }),
        offer({ action: 'archive' }),
      ]);
    });

    it('disables archive with open-tasks and their number (One open task at delivery)', () => {
      expect(cardOffers(delivered({ tasks: { done: 11, total: 12 } }), completed, local)).toEqual([
        offer({ action: 'sync', primary: false, enabled: false, reason: 'open-tasks', openTasks: 1 }),
        offer({ action: 'archive', enabled: false, reason: 'open-tasks', openTasks: 1 }),
      ]);
    });

    it('counts several open tasks (Several open tasks at delivery)', () => {
      expect(cardOffers(delivered({ tasks: { done: 9, total: 12 } }), completed, local)).toEqual([
        offer({ action: 'sync', primary: false, enabled: false, reason: 'open-tasks', openTasks: 3 }),
        offer({ action: 'archive', enabled: false, reason: 'open-tasks', openTasks: 3 }),
      ]);
    });

    it.each([
      ['no tasks.md', null],
      ['no numbered task', { done: 0, total: 0 }],
    ])('disables archive with no-tasks for %s (No numbered task)', (_, tasks) => {
      expect(cardOffers(delivered({ tasks }), completed, local)).toEqual([
        offer({ action: 'sync', primary: false, enabled: false, reason: 'no-tasks' }),
        offer({ action: 'archive', enabled: false, reason: 'no-tasks' }),
      ]);
    });

    it('disables archive with drafting-branch-left when the drafting branch outlives the acceptance on main (Drafting branch left after the merge)', () => {
      expect(cardOffers(delivered({ tasks: { done: 12, total: 12 }, draftingBranch: true }), completed, local)).toEqual([
        offer({ action: 'sync', primary: false, enabled: false, reason: 'drafting-branch-left' }),
        offer({ action: 'archive', enabled: false, reason: 'drafting-branch-left' }),
      ]);
    });

    it('gives open-tasks before drafting-branch-left', () => {
      expect(cardOffers(delivered({ tasks: { done: 11, total: 12 }, draftingBranch: true }), completed, local)).toEqual([
        offer({ action: 'sync', primary: false, enabled: false, reason: 'open-tasks', openTasks: 1 }),
        offer({ action: 'archive', enabled: false, reason: 'open-tasks', openTasks: 1 }),
      ]);
    });

    it('offers merge, primary, while the archive waits for its merge (Archived in a run)', () => {
      expect(cardOffers(delivered({ tasks: { done: 12, total: 12 }, archived: 'branch' }), completed, local)).toEqual([offer({ action: 'merge' })]);
    });

    it('offers nothing once the archive is on main', () => {
      expect(cardOffers(delivered({ tasks: { done: 12, total: 12 }, archived: 'main' }), completed, local)).toEqual([]);
    });
  });

  const cards: BacklogItem[] = [
    item(),
    item({ project: null }),
    item({ progress: known({ draftingBranch: true }) }),
    item({ progress: known({ accepted: 'main' }) }),
    item({ project: 'gladia', progress: known({ accepted: 'main' }) }),
    item({ status: 'ready', progress: known({ accepted: 'main' }) }),
    item({ status: 'in-progress', progress: known({ accepted: 'main', tasks: { done: 5, total: 12 } }) }),
    item({ status: 'done', progress: known({ accepted: 'main', tasks: { done: 12, total: 12 } }) }),
    item({ status: 'done', progress: known({ accepted: 'main', tasks: { done: 11, total: 12 } }) }),
    item({ progress: known({ draftingBranch: true, accepted: 'branch' }) }),
    item({ status: 'in-progress', progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv' }) }),
    item({ status: 'in-review', lastMerge: null, progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv' }) }),
    item({ status: 'done', progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, archived: 'branch' }) }),
    item({ gated: true, progress: known({ draftingBranch: true }) }),
    item({ gated: true, status: 'in-progress', progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv' }) }),
    item({ gated: true, status: 'in-review', progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv' }) }),
  ];

  it.each([launched, running, pending])('offers nothing while the run is active (Active run)', (run) => {
    for (const card of cards) {
      expect(cardOffers({ ...card, runs: ['r1'] }, run, local)).toEqual([]);
    }
  });

  it('disables every offer with local-writes without local writes (Without local writes)', () => {
    for (const card of cards) {
      const offered = cardOffers(card, completed, local);
      const disabled = cardOffers(card, completed, { localWrites: false });
      expect(disabled.map((o) => [o.action, o.primary])).toEqual(offered.map((o) => [o.action, o.primary]));
      for (const o of disabled) {
        expect([o.enabled, o.reason]).toEqual([false, 'local-writes']);
      }
    }
  });

  it('offers nothing without local writes while the run is active (Active run)', () => {
    for (const card of cards) {
      expect(cardOffers({ ...card, runs: ['r1'] }, running, { localWrites: false })).toEqual([]);
    }
  });

  it('marks one offer at most as primary', () => {
    for (const card of cards) {
      expect(cardOffers(card, completed, local).filter((o) => o.primary).length).toBeLessThanOrEqual(1);
    }
  });
});

describe('cardOffers of the gate', () => {
  type Outcome = NonNullable<BacklogItem['lastMerge']>['outcome'] | 'verified';
  const merge = (outcome: Outcome, branch = 'change/export-csv') =>
    ({ run: 'm1', branch, outcome, commit: 'c0ffee1', forgeStatus: outcome === 'forge_refused' ? 405 : null }) as unknown as BacklogItem['lastMerge'];
  const accepted = (over: Partial<Extract<ChangeProgress, { known: true }>> = {}) =>
    known({ accepted: 'main', changeBranch: 'change/export-csv', ...over });
  const all = { done: 12, total: 12 };

  // One row per row of the tables of « Actions before the acceptance », « Actions after the acceptance »
  // and « Actions of a delivered change », for a project that is not gated and for a gated project.
  const rows: [string, Partial<BacklogItem>, LastRun, ActionOffer[]][] = [
    ['Idée', { change: 'feat-export-csv' }, none, [offer({ action: 'draft' })]],
    [
      'Brouillon of a project that is not gated',
      { gated: false, progress: known({ draftingBranch: true }) },
      none,
      [offer({ action: 'review', primary: false }), offer({ action: 'accept' }), offer({ action: 'revise', primary: false })],
    ],
    [
      'Brouillon of a gated project',
      { gated: true, progress: known({ draftingBranch: true }) },
      none,
      [offer({ action: 'review', primary: false }), offer({ action: 'merge' }), offer({ action: 'revise', primary: false })],
    ],
    ['Acceptation à fusionner', { gated: false, progress: known({ draftingBranch: true, accepted: 'branch' }) }, none, [offer({ action: 'merge' })]],
    ['Accepté', { progress: known({ accepted: 'main' }) }, none, [offer({ action: 'confirm' })]],
    ['Prêt', { status: 'ready', progress: accepted({ changeBranch: null }) }, none, [offer({ action: 'apply' })]],
    ['En cours', { status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: { done: 5, total: 12 } }) }, completed, [offer({ action: 'apply' })]],
    ['Pull request à ouvrir', { status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: all }) }, completed, [offer({ action: 'merge' })]],
    ['Pull request à ouvrir of a gated project', { gated: true, status: 'in-progress', runs: ['r1'], progress: accepted({ tasks: all }) }, completed, [offer({ action: 'merge' })]],
    ['En attente de votre réponse', { status: 'awaiting-answer', runs: ['r1'], progress: accepted() }, completed, [offer({ action: 'answer' })]],
    ['À relire, every task done', { status: 'in-review', runs: ['r1'], progress: accepted({ tasks: all }) }, completed, [offer({ action: 'merge' })]],
    ['À relire of a gated project, every task done', { gated: true, status: 'in-review', runs: ['r1'], progress: accepted({ tasks: all }) }, completed, [offer({ action: 'merge' })]],
    [
      'Livré, archive none',
      { status: 'done', runs: ['r1'], progress: accepted({ tasks: all }) },
      completed,
      [offer({ action: 'sync', primary: false }), offer({ action: 'archive' })],
    ],
    ['Livré, archive branch', { status: 'done', runs: ['r1'], progress: accepted({ tasks: all, archived: 'branch' }) }, completed, [offer({ action: 'merge' })]],
    ['Livré, archive main', { status: 'done', runs: ['r1'], progress: accepted({ tasks: all, archived: 'main' }) }, completed, []],
  ];

  it.each(rows)('offers exactly the actions of the row %s', (_, over, run, expected) => {
    expect(cardOffers(item(over), run, local)).toEqual(expected);
  });

  it('offers merge in place of accept at the draft stage of a gated project (Draft of a gated project)', () => {
    const actions = cardOffers(item({ gated: true, progress: known({ draftingBranch: true }) }), none, local).map((o) => o.action);
    expect(actions).toContain('merge');
    expect(actions).not.toContain('accept');
  });

  it('offers accept, not merge, at the draft stage of a project that is not gated (Accept a drafted change)', () => {
    const actions = cardOffers(item({ gated: false, progress: known({ draftingBranch: true }) }), none, local).map((o) => o.action);
    expect(actions).toContain('accept');
    expect(actions).not.toContain('merge');
  });

  it('offers accept at the draft stage of an item that carries no gated field', () => {
    expect(cardOffers(item({ progress: known({ draftingBranch: true }) }), none, local).map((o) => o.action)).toEqual(['review', 'accept', 'revise']);
  });

  it('offers merge again at the draft stage of a gated project after main moved (New verification stopped on the tooling paths)', () => {
    const draft = item({ gated: true, runs: ['m1'], lastMerge: merge('main_moved', 'docs/propose-export-csv'), progress: known({ draftingBranch: true }) });
    expect(cardOffers(draft, completed, local)).toContainEqual(offer({ action: 'merge' }));
  });

  describe('last merge verified (Advance waiting for the forge)', () => {
    it('offers nothing at the draft stage of a gated project', () => {
      const draft = item({ gated: true, runs: ['m1'], lastMerge: merge('verified', 'docs/propose-export-csv'), progress: known({ draftingBranch: true }) });
      expect(cardOffers(draft, completed, local)).toEqual([]);
    });

    it('offers nothing in in-review with every task done', () => {
      const review = item({ gated: true, status: 'in-review', runs: ['m1'], lastMerge: merge('verified'), progress: accepted({ tasks: all }) });
      expect(cardOffers(review, completed, local)).toEqual([]);
    });

    it('offers nothing on a pull request to open', () => {
      const applied = item({ gated: true, status: 'in-progress', runs: ['m1'], lastMerge: merge('verified'), progress: accepted({ tasks: all }) });
      expect(cardOffers(applied, completed, local)).toEqual([]);
    });

    it('offers nothing while the archive waits for its merge', () => {
      const archived = item({ gated: true, status: 'done', runs: ['m1'], lastMerge: merge('verified', 'docs/propose-export-csv'), progress: accepted({ tasks: all, archived: 'branch' }) });
      expect(cardOffers(archived, completed, local)).toEqual([]);
    });

    it('offers nothing either without local writes', () => {
      const review = item({ gated: true, status: 'in-review', runs: ['m1'], lastMerge: merge('verified'), progress: accepted({ tasks: all }) });
      expect(cardOffers(review, completed, { localWrites: false })).toEqual([]);
    });
  });

  it.each(['main_moved', 'conflict', 'tests_failed', 'branch_moved', 'forge_refused', 'run_failed'] as const)(
    'offers merge in in-review of a gated project with every task done after the outcome %s (Offers of a card to review)',
    (outcome) => {
      const review = item({ gated: true, status: 'in-review', runs: ['m1'], lastMerge: merge(outcome), progress: accepted({ tasks: all }) });
      expect(cardOffers(review, completed, local)).toEqual([offer({ action: 'merge' })]);
    },
  );

  it('offers nothing while the new verification after main moved is running (Verification again after main moved)', () => {
    const review = item({ gated: true, status: 'in-review', runs: ['m1', 'm2'], lastMerge: merge(null), progress: accepted({ tasks: all }) });
    expect(cardOffers(review, { kind: 'listed', id: 'm2', status: 'running' }, local)).toEqual([]);
  });

  it('offers merge in in-progress after a retry ended on a conflict (Retry ended on a conflict)', () => {
    const retried = item({ gated: true, status: 'in-progress', runs: ['m2'], lastMerge: merge('conflict'), progress: accepted({ tasks: all }) });
    expect(cardOffers(retried, completed, local)).toEqual([offer({ action: 'merge' })]);
  });

  it('offers apply in in-progress after a new verification refused with open tasks (New verification refused with open tasks)', () => {
    const refused = item({ gated: true, status: 'in-progress', runs: ['m1'], lastMerge: merge('main_moved'), progress: accepted({ tasks: { done: 11, total: 12 } }) });
    expect(cardOffers(refused, completed, local)).toEqual([offer({ action: 'apply' })]);
  });

  it('offers nothing on a gated project while the progress is unknown (Progress unknown)', () => {
    expect(cardOffers(item({ gated: true, runs: ['r1'], progress: unknown }), completed, local)).toEqual([]);
    expect(cardOffers(item({ gated: true, status: 'in-review', runs: ['r1'], progress: unknown }), completed, local)).toEqual([]);
  });

  it('disables merge with local-writes at the draft stage of a gated project without local writes (Without local writes)', () => {
    expect(cardOffers(item({ gated: true, progress: known({ draftingBranch: true }) }), none, { localWrites: false })).toEqual([
      offer({ action: 'review', primary: false, enabled: false, reason: 'local-writes' }),
      offer({ action: 'merge', enabled: false, reason: 'local-writes' }),
      offer({ action: 'revise', primary: false, enabled: false, reason: 'local-writes' }),
    ]);
  });

  it('marks one offer at most as primary on every row (Actions of a card)', () => {
    for (const [, over, run] of rows) {
      for (const localWrites of [true, false]) {
        expect(cardOffers(item(over), run, { localWrites }).filter((o) => o.primary).length).toBeLessThanOrEqual(1);
      }
    }
  });
});

describe('revisionOf (Revision of a change)', () => {
  const reviewed = (status: string, blocking: number): ChangeProgress =>
    known({ draftingBranch: true, review: { status, blocking, nonBlocking: 2, nitpick: 3 } });

  it('resolves a review that reads revise with 1 blocking finding (Blockers to resolve)', () => {
    expect(revisionOf(reviewed('revise', 1))).toBe('resolve');
  });

  it('updates on a review that reads revise with no blocking finding', () => {
    expect(revisionOf(reviewed('revise', 0))).toBe('update');
  });

  it('updates on a review accepted despite 1 blocking finding (Review accepted despite its Blockers)', () => {
    expect(revisionOf(reviewed('accepted', 1))).toBe('update');
  });

  it('updates when the change has no review (Fixes written)', () => {
    expect(revisionOf(known({ draftingBranch: true }))).toBe('update');
    expect(revisionOf(null)).toBe('update');
  });
});

describe('cardOffers for an owner/repo without cluster project', () => {
  it('offers draft and apply without the no-project reason', () => {
    expect(cardOffers(item({ project: 'acme/api', change: 'feat-export-csv' }), none, local)).toEqual([offer({ action: 'draft' })]);
    const ready = cardOffers(item({ project: 'acme/api', status: 'ready', progress: known({ accepted: 'main' }) }), none, local);
    expect(ready.map((o) => [o.action, o.reason])).toEqual([['apply', null]]);
  });
});

interface ColumnCase {
  readonly name: string;
  readonly status: ItemStatus;
  /** The progress without its URLs, branch and review counts, which the column does not read. */
  readonly progress: Omit<Extract<ChangeProgress, { known: true }>, 'draftingBranchUrl' | 'changeBranch' | 'changeBranchUrl' | 'review'> | Extract<ChangeProgress, { known: false }> | null;
  readonly runs: number;
  readonly lastRun: { readonly kind: 'none' | 'listed' | 'not-found'; readonly status?: string };
  readonly column: string;
}

describe('Column of a card, shared with the Go board', () => {
  const cases = JSON.parse(readFileSync(new URL('../../../internal/projects/domain/testdata/board-columns.json', import.meta.url), 'utf8')) as ColumnCase[];

  it('reads the cases of internal/projects/domain/testdata/board-columns.json', () => {
    expect(cases.length).toBeGreaterThan(10);
  });

  for (const c of cases) {
    it(c.name, () => {
      const progress: ChangeProgress | null =
        c.progress === null || !c.progress.known
          ? c.progress
          : { draftingBranchUrl: null, changeBranch: null, changeBranchUrl: null, review: null, ...c.progress };
      const runs = Array.from({ length: c.runs }, (_, k) => `run-${k}`);
      const runId = runs.at(-1) ?? 'run-x';
      const lastRun: LastRun =
        c.lastRun.kind === 'none'
          ? { kind: 'none' }
          : c.lastRun.kind === 'listed'
            ? { kind: 'listed', id: runId, status: c.lastRun.status as Extract<LastRun, { kind: 'listed' }>['status'] }
            : { kind: 'not-found', id: runId };
      expect(columnOf(item({ status: c.status, progress, runs }), lastRun)).toBe(c.column);
    });
  }
});
