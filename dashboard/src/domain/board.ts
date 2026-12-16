import { isActive, isTypedChangeName, type BacklogItem, type LastRun } from './backlog';
import type { RepositoryDirectory } from './repositories';

export type Column = 'idea' | 'design' | 'ready' | 'in-progress' | 'awaiting-answer' | 'in-review' | 'done';

export const COLUMNS: readonly Column[] = ['idea', 'design', 'ready', 'in-progress', 'awaiting-answer', 'in-review', 'done'];

export type Place = 'none' | 'branch' | 'main';

export type ChangeProgress =
  | {
      readonly known: true;
      readonly draftingBranch: boolean;
      readonly accepted: Place;
      readonly archived: Place;
      readonly tasks: { readonly done: number; readonly total: number } | null;
      readonly draftingBranchUrl: string | null;
      /** The build branch found on the forge: `<type>/<name>` of pack openspec-tdd 0.11.0, or `change/<change>` of an older pack. */
      readonly changeBranch: string | null;
      readonly changeBranchUrl: string | null;
      /** The findings of the EGM review record of the change in each severity; null when the change has none. */
      readonly review: {
        /** The status of the review record; null when the record has none. */
        readonly status: string | null;
        readonly blocking: number;
        readonly nonBlocking: number;
        readonly nitpick: number;
      } | null;
    }
  | { readonly known: false; readonly reason: 'untracked-project' | 'forge-unavailable' };

/** The column of a card, from its status, its progress and its last run (design D4). */
export function columnOf(item: BacklogItem, lastRun: LastRun): Column {
  if (item.status === 'ready') {
    return isActive(lastRun) ? 'in-progress' : 'ready';
  }
  if (item.status !== 'backlog') {
    return item.status;
  }
  const p = item.progress;
  const designed =
    isActive(lastRun) ||
    (p !== null &&
      (p.known
        ? p.draftingBranch || p.accepted !== 'none' || p.archived !== 'none' || p.tasks !== null
        : item.runs.length > 0));
  return designed ? 'design' : 'idea';
}

export type DesignStage = 'draft' | 'accepted-on-branch' | 'accepted';

const DESIGN_STAGE: Record<Place, DesignStage> = { none: 'draft', branch: 'accepted-on-branch', main: 'accepted' };

export function designStageOf(progress: ChangeProgress): DesignStage | null {
  return progress.known ? DESIGN_STAGE[progress.accepted] : null;
}

/** The workflow that revises a change: resolve while its review reads revise with Blockers, update otherwise. */
export function revisionOf(progress: ChangeProgress | null): 'resolve' | 'update' {
  const review = progress?.known === true ? progress.review : null;
  return review !== null && review.status === 'revise' && review.blocking > 0 ? 'resolve' : 'update';
}

export type ArchiveStage ='none' | 'to-merge' | 'archived';

const ARCHIVE_STAGE: Record<Place, ArchiveStage> = { none: 'none', branch: 'to-merge', main: 'archived' };

export function archiveStageOf(progress: ChangeProgress | null): ArchiveStage {
  return progress?.known === true ? ARCHIVE_STAGE[progress.archived] : 'none';
}

const allTasksDone = (progress: ChangeProgress | null): boolean =>
  progress?.known === true && progress.tasks !== null && progress.tasks.done === progress.tasks.total;

/** The stage « Pull request à ouvrir »: an in-progress item, no active run, every numbered task done. */
export function pullRequestToOpen(item: BacklogItem, lastRun: LastRun): boolean {
  const p = item.progress;
  return item.status === 'in-progress' && !isActive(lastRun) && p?.known === true && p.tasks !== null && p.tasks.total > 0 && allTasksDone(p);
}

export type BoardAction = 'draft' | 'review' | 'accept' | 'revise' | 'apply' | 'sync' | 'archive' | 'confirm' | 'merge' | 'answer';

/** The actions that start a run of a workflow. */
export type RunAction = Exclude<BoardAction, 'confirm' | 'answer'>;

export const WORKFLOW_OF = {
  draft: 'openspec-tdd/flow-propose',
  review: 'openspec-tdd/flow-review',
  accept: 'openspec-tdd/flow-accept',
  revise: 'openspec-tdd/flow-update',
  apply: 'openspec-tdd/flow-apply',
  sync: 'openspec-tdd/flow-sync',
  archive: 'openspec-tdd/flow-archive',
  merge: 'merge-change',
} as const;

export type DisabledReason =
  | 'no-project'
  | 'open-tasks'
  | 'no-tasks'
  | 'drafting-branch-left'
  | 'all-tasks-done'
  | 'untyped-name'
  | 'no-build-branch'
  | 'local-writes';

export interface ActionOffer {
  readonly action: BoardAction;
  readonly primary: boolean;
  readonly enabled: boolean;
  readonly reason: DisabledReason | null;
  readonly openTasks: number;
}

const offer = (action: BoardAction, reason: DisabledReason | null = null, openTasks = 0, primary = true): ActionOffer => ({
  action,
  primary,
  enabled: reason === null,
  reason,
  openTasks,
});

/** Sync and archive both run on `docs/propose-<change>` once every task is done: same reasons for both. */
function deliveredOffer(action: 'sync' | 'archive', progress: ChangeProgress | null): ActionOffer {
  const primary = action === 'archive';
  const tasks = progress?.known === true ? progress.tasks : null;
  if (tasks === null || tasks.total === 0) {
    return offer(action, 'no-tasks', 0, primary);
  }
  if (tasks.done < tasks.total) {
    return offer(action, 'open-tasks', tasks.total - tasks.done, primary);
  }
  if (progress?.known === true && progress.draftingBranch && progress.accepted === 'main') {
    return offer(action, 'drafting-branch-left', 0, primary);
  }
  return offer(action, null, 0, primary);
}

/** The offers of a card: the tables of dashboard-ui « Actions before / after the acceptance » and « Actions of a delivered change ». `answer` starts no workflow. */
export function cardOffers(
  item: BacklogItem,
  lastRun: LastRun,
  page: { readonly localWrites: boolean; readonly repositories?: RepositoryDirectory },
): readonly ActionOffer[] {
  const p = item.progress;
  if (isActive(lastRun) || p?.known === false || item.lastMerge?.outcome === 'verified') {
    return [];
  }
  const offers = writableOffers(item, lastRun, p);
  return page.localWrites ? offers : offers.map((o) => ({ ...o, enabled: false, reason: 'local-writes' }));
}

function writableOffers(item: BacklogItem, lastRun: LastRun, p: ChangeProgress | null): readonly ActionOffer[] {
  const noProject = item.project === null ? 'no-project' : null;
  switch (columnOf(item, lastRun)) {
    case 'idea':
      return [offer('draft', noProject ?? (isTypedChangeName(item.change ?? '') ? null : 'untyped-name'))];
    case 'design':
      // ponytail: a design card always has a known progress here (no active run, unknown excluded above).
      switch (p === null ? null : designStageOf(p)) {
        case 'draft':
          return [offer('review', null, 0, false), offer(item.gated === true ? 'merge' : 'accept'), offer('revise', null, 0, false)];
        case 'accepted-on-branch':
          return [offer('merge')];
        case 'accepted':
          return [offer('confirm')];
        default:
          return [];
      }
    case 'ready':
    case 'in-progress':
      if (pullRequestToOpen(item, lastRun)) {
        // pullRequestToOpen holds only on a known progress; merge checks its build branch.
        return [offer('merge', p?.known === true && p.changeBranch !== null ? null : 'no-build-branch')];
      }
      if (noProject === null && allTasksDone(p) && p?.known === true && p.changeBranch !== null) {
        // Every task done outside the board (a ready item with a build branch on the forge): the branch waits for its merge.
        return [offer('merge')];
      }
      return [offer('apply', noProject ?? (allTasksDone(p) ? 'all-tasks-done' : null))];
    case 'awaiting-answer':
      return [offer('answer')];
    case 'in-review':
      // Whatever item.lastMerge holds (design D6): a failed merge leaves the item in review.
      return p?.known === true && p.tasks !== null && p.tasks.total > 0 && allTasksDone(p) ? [offer('merge')] : [];
    case 'done':
      switch (archiveStageOf(p)) {
        case 'none':
          return [deliveredOffer('sync', p), deliveredOffer('archive', p)];
        case 'to-merge':
          return [offer('merge')];
        default:
          return [];
      }
    default:
      return [];
  }
}
