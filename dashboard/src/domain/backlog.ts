import type { ChangeProgress } from './board';
import type { RunStatus } from './run';
import type { RepositoryDirectory } from './repositories';

export type ItemStatus = 'backlog' | 'ready' | 'in-progress' | 'awaiting-answer' | 'in-review' | 'done';

export type Priority = 'P0' | 'P1' | 'P2' | 'P3';

export interface BacklogItem {
  readonly id: string;
  readonly type: 'Epic' | 'Task' | 'Sub-task' | 'Bug' | 'Spike';
  readonly title: string;
  readonly description: string;
  readonly priority: Priority;
  readonly project: string | null;
  readonly change: string | null;
  readonly status: ItemStatus;
  readonly blocked: boolean;
  readonly runs: readonly string[];
  /** Null for an item without change or project: such a card follows the rules of the Backlog page. */
  readonly progress: ChangeProgress | null;
  /** The last run of the item was cancelled for budget. */
  readonly stoppedForBudget?: boolean;
  /** The last merge run of the item; absent or null without a merge link. */
  readonly lastMerge?: LastMerge | null;
  /** The project of the item merges through the gate: « Fusionner » takes the place of « Accepter ». */
  readonly gated?: boolean;
}

export interface LastMerge {
  readonly run: string;
  readonly branch: string;
  /** Null while the merge run has no recorded end; `verified` while the advance of main waits for the forge. */
  readonly outcome: 'merged' | 'verified' | 'conflict' | 'tests_failed' | 'branch_moved' | 'main_moved' | 'forge_refused' | 'run_failed' | null;
  /** HTTP status of the forge for `forge_refused`; null otherwise. */
  readonly forgeStatus: number | null;
  /** The commit the merge run tested; absent or null while none is recorded. */
  readonly commit?: string | null;
  /** `main_moved` while a verification started after main moved has no outcome; absent or null otherwise. */
  readonly after?: 'main_moved' | null;
}

export type GateEventType =
  | 'verification_requested'
  | 'verification_refused'
  | 'verification_passed'
  | 'verification_failed'
  | 'main_moved'
  | 'branch_moved'
  | 'forge_refused'
  | 'main_advanced';

/** One step of the gate of a change; the fields other than `type` and `at` are absent when not set. */
export interface GateEvent {
  readonly type: GateEventType;
  readonly at: Date;
  readonly run?: string;
  readonly branch?: string;
  readonly commit?: string;
  readonly base?: string;
  readonly image?: string;
  readonly author?: string;
  readonly outcome?: string;
  /** The code of a `verification_refused`. */
  readonly code?: string;
  /** The cause of a `verification_failed`. */
  readonly cause?: string;
  /** HTTP status of the forge for `forge_refused`. */
  readonly status?: number;
  /** The tooling paths of a `verification_refused` with `tooling_changed`. */
  readonly paths?: readonly string[];
}

/** Whether the project of an item is gated, and the gate events of its change in append order. */
export interface Gate {
  readonly gated: boolean;
  readonly events: readonly GateEvent[];
}

export type LastRun =
  | { readonly kind: 'none' }
  | { readonly kind: 'listed'; readonly id: string; readonly status: RunStatus }
  | { readonly kind: 'launched'; readonly id: string }
  | { readonly kind: 'not-found'; readonly id: string };

/** How long a run launched by the page counts as pending while the runs API does not list it yet. */
export const LAUNCH_GRACE_MS = 30_000;

export function lastRunOf(runId: string | null, read: RunStatus | 'not-found', launchedAt: Date | null, now: Date): LastRun {
  if (runId === null) {
    return { kind: 'none' };
  }
  if (read !== 'not-found') {
    return { kind: 'listed', id: runId, status: read };
  }
  if (launchedAt !== null && now.getTime() - launchedAt.getTime() < LAUNCH_GRACE_MS) {
    return { kind: 'launched', id: runId };
  }
  return { kind: 'not-found', id: runId };
}

/** Priority first (P0 before P3), then title. */
export function backlogOrder(a: BacklogItem, b: BacklogItem): number {
  return a.priority.localeCompare(b.priority) || a.title.localeCompare(b.title, 'fr');
}

export const CHANGE_NAME = /^[a-z0-9][a-z0-9-]*$/;

const CHANGE_NAME_MAX = 60;

/** Slug of a title: accents removed, lower case, every other run of characters replaced by one dash. */
export function changeNameOf(title: string): string {
  const trim = (s: string): string => s.replace(/^-+|-+$/g, '');
  const slug = trim(
    title
      .normalize('NFD')
      .replace(/\p{M}/gu, '')
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-'),
  );
  return trim(slug.slice(0, CHANGE_NAME_MAX));
}

/**
 * The types a change name starts with, followed by a dash: the list of pack openspec-tdd 0.11.0, whose flow-propose stops on a
 * new change without one. internal/projects/domain/testdata/change-types.json holds the same list for the Go domain.
 */
export const CHANGE_TYPES = ['build', 'chore', 'ci', 'docs', 'feat', 'fix', 'perf', 'refactor', 'revert', 'spike', 'style', 'test'] as const;

/** A name whose text before the first dash is a type of `CHANGE_TYPES`, with something after the dash. */
export function isTypedChangeName(name: string): boolean {
  const dash = name.indexOf('-');
  return dash > 0 && dash < name.length - 1 && (CHANGE_TYPES as readonly string[]).includes(name.slice(0, dash));
}

/** The change name the form proposes for a title: `feat-` and its slug, at most 60 characters; empty for an empty title. */
export function prefilledChangeNameOf(title: string): string {
  const slug = changeNameOf(title);
  return slug === '' ? '' : `feat-${slug}`.slice(0, CHANGE_NAME_MAX).replace(/-+$/, '');
}

export function draftingRequestOf(item: BacklogItem): string {
  return item.description === '' ? item.title : `${item.title}\n\n${item.description}`;
}

export interface CardActions {
  readonly confirm: boolean;
  readonly draft: boolean;
  readonly draftDisabledReason: 'no-project' | 'untyped-name' | null;
}

export const isActive = (run: LastRun): boolean =>
  run.kind === 'launched' || (run.kind === 'listed' && (run.status === 'pending' || run.status === 'running'));

export function cardActions(
  item: BacklogItem,
  lastRun: LastRun,
  page: { readonly localWrites: boolean; readonly repositories?: RepositoryDirectory },
): CardActions {
  const open = item.status === 'backlog' && !isActive(lastRun);
  const draftBlocked = item.project === null ? 'no-project' : isTypedChangeName(item.change ?? '') ? null : 'untyped-name';
  return {
    confirm: open,
    draft: open && page.localWrites && draftBlocked === null,
    draftDisabledReason: open && page.localWrites ? draftBlocked : null,
  };
}
