import type { BacklogItem, LastRun, Priority } from './backlog';
import type { Column } from './board';
import type { BuildBranch } from './forge-links';
import type { RunStatus } from './run';

/** `unknown`: a milestone the last read of the forge did not list, such as one deleted since; its title is then empty. */
export type MilestoneState = 'open' | 'closed' | 'unknown';

export interface Milestone {
  readonly id: number;
  readonly title: string;
  readonly dueOn: Date | null;
  readonly state: MilestoneState;
  /** The due date has passed and the milestone is not closed. */
  readonly late: boolean;
}

/** An item of the board, with the client (owner of its repository) and the milestone it is attached to. */
export interface KanbanItem extends BacklogItem {
  /** `owner/repo`; null without project, for a project the dashboard does not list yet, or an external repository. */
  readonly repository: string | null;
  readonly client: string | null;
  readonly milestone: Milestone | null;
  /** The build branch of the change on the forge; null when the forge holds none or the item has no repository on it. */
  readonly buildBranch: BuildBranch | null;
}

/**
 * Why a run listed failed or lost ended so: the failed step (null when the run failed outside awf), the reason code of a
 * failure outside awf (null otherwise), and one line of the failure without stack trace (null when the source gives none).
 */
export interface RunCause {
  readonly step: string | null;
  readonly reason: string | null;
  readonly summary: string | null;
}

/**
 * Where an active run stands: its workflow as awf names it, the step it runs (null while none runs), the steps that ended,
 * the steps of its workflow (null when the server does not hold its definition), and when it started.
 */
export interface RunProgress {
  readonly workflow: string;
  readonly currentStep: string | null;
  readonly stepsDone: number;
  readonly stepsTotal: number | null;
  readonly startedAt: Date;
}

/**
 * The last run of a card as the server lists it; `status` is null for a run it does not list, `cause` null unless it
 * failed, `progress` null unless it is pending or running.
 */
export interface BoardRun {
  readonly id: string;
  readonly status: RunStatus | null;
  readonly cause: RunCause | null;
  readonly progress: RunProgress | null;
}

export interface KanbanCard {
  readonly item: KanbanItem;
  readonly lastRun: BoardRun | null;
}

export interface KanbanColumn {
  readonly id: Column;
  /** Cards of the column under the filters; `cards` holds the first of them only. */
  readonly total: number;
  readonly cards: readonly KanbanCard[];
}

export interface ClientCount {
  readonly client: string;
  readonly cards: number;
}

export interface KanbanBoard {
  /** Every column, in the order of the board. */
  readonly columns: readonly KanbanColumn[];
  /** Cards of each client under every filter but the clients. */
  readonly clients: readonly ClientCount[];
}

/** A milestone id, `none` for the items without milestone, or null for every item. */
export type MilestoneFilter = number | 'none' | null;

/** The filters of the board and of the items; an empty list matches everything, a list matches any of its values. */
export interface KanbanFilter {
  readonly clients: readonly string[];
  readonly repositories: readonly string[];
  readonly priorities: readonly Priority[];
  readonly milestone: MilestoneFilter;
}

export const NO_FILTER: KanbanFilter = { clients: [], repositories: [], priorities: [], milestone: null };

/** The last run of a card, in the shape `columnOf` and `cardOffers` read. The launch grace of the page stays its own. */
export function lastRunOfCard(run: BoardRun | null): LastRun {
  if (run === null) {
    return { kind: 'none' };
  }
  return run.status === null ? { kind: 'not-found', id: run.id } : { kind: 'listed', id: run.id, status: run.status };
}

/** The query parameters of a filter, a repeated parameter per value, in the order of api/openapi.yaml. */
export function filterParams(filter: KanbanFilter): readonly (readonly [string, string])[] {
  return [
    ...filter.clients.map((c) => ['client', c] as const),
    ...filter.repositories.map((r) => ['repository', r] as const),
    ...filter.priorities.map((p) => ['priority', p] as const),
    ...(filter.milestone === null ? [] : [['milestone', String(filter.milestone)] as const]),
  ];
}

/** Adds a client to the selection, or removes it, without case, when it is selected already. */
export function toggleClient(filter: KanbanFilter, client: string): KanbanFilter {
  const key = client.toLowerCase();
  const selected = filter.clients.some((c) => c.toLowerCase() === key);
  return { ...filter, clients: selected ? filter.clients.filter((c) => c.toLowerCase() !== key) : [...filter.clients, client] };
}

/**
 * The milestone filter of the board page: every card, a milestone id, the cards without milestone, or two filters the page
 * applies to the cards it read, the server having no such filter.
 */
export type MilestoneChoice = 'all' | 'none' | 'due-this-week' | 'late' | number;

/** How the board groups its cards in rows across the columns; `none` shows the columns alone. */
export type Lanes = 'none' | 'client' | 'repository' | 'milestone' | 'priority';

export const LANES: readonly Lanes[] = ['none', 'client', 'repository', 'milestone', 'priority'];

/** The lanes the page of a client offers: its client is fixed, so lanes by client would hold a single one. */
export const CLIENT_LANES: readonly Lanes[] = ['repository', 'milestone', 'none'];

const PRIORITY_ORDER: readonly Priority[] = ['P0', 'P1', 'P2', 'P3'];

/** What the board page shows: the filters, the lanes and the search, as the query of its URL holds them. */
export interface Selection {
  readonly clients: readonly string[];
  readonly priorities: readonly Priority[];
  readonly milestone: MilestoneChoice;
  readonly lanes: Lanes;
  readonly search: string;
}

export const DEFAULT_SELECTION: Selection = { clients: [], priorities: [], milestone: 'all', lanes: 'none', search: '' };

const MILESTONE_ID = /^[1-9][0-9]*$/;

const milestoneChoiceOf = (value: string | null): MilestoneChoice => {
  if (value === 'none' || value === 'due-this-week' || value === 'late') {
    return value;
  }
  return value !== null && MILESTONE_ID.test(value) ? Number(value) : 'all';
};

/** The selection of a URL query; a value it does not know falls back to its default. */
export function parseSelection(query: URLSearchParams): Selection {
  const lanes = query.get('lanes');
  return {
    clients: query.getAll('client').filter((c) => c.trim() !== ''),
    priorities: PRIORITY_ORDER.filter((p) => query.getAll('priority').includes(p)),
    milestone: milestoneChoiceOf(query.get('milestone')),
    lanes: LANES.find((l) => l === lanes) ?? 'none',
    search: (query.get('q') ?? '').trim(),
  };
}

/** The URL query of a selection, without the values that are the default. */
export function selectionParams(s: Selection): URLSearchParams {
  const q = new URLSearchParams();
  s.clients.forEach((c) => q.append('client', c));
  s.priorities.forEach((p) => q.append('priority', p));
  if (s.milestone !== 'all') q.set('milestone', String(s.milestone));
  if (s.lanes !== 'none') q.set('lanes', s.lanes);
  if (s.search.trim() !== '') q.set('q', s.search.trim());
  return q;
}

/**
 * The selection of the page of a client, `/client?owner=…`: its client is the owner, whatever the query says, and its cards
 * are grouped by repository unless the query names other lanes.
 */
export function clientSelection(query: URLSearchParams, owner: string): Selection {
  const lanes = query.get('lanes');
  return { ...parseSelection(query), clients: [owner], lanes: CLIENT_LANES.find((l) => l === lanes) ?? 'repository' };
}

/** The URL query of the page of a client: the owner, then the selection without its clients; « none » is written, the default lanes are not. */
export function clientSelectionParams(s: Selection, owner: string): URLSearchParams {
  const q = selectionParams({ ...s, clients: [], lanes: 'none' });
  const params: [string, string][] = [['owner', owner], ...[...q].filter(([key]) => key !== 'q')];
  if (s.lanes !== 'repository') params.push(['lanes', s.lanes]);
  if (q.has('q')) params.push(['q', q.get('q')!]);
  return new URLSearchParams(params);
}

/** The filter the server applies for a selection. */
export function filterOfSelection(s: Selection): KanbanFilter {
  const milestone: MilestoneFilter = typeof s.milestone === 'number' || s.milestone === 'none' ? s.milestone : null;
  return { clients: s.clients, repositories: [], priorities: s.priorities, milestone };
}

/** Adds a priority to the selection, or removes it when selected; null clears every priority. */
export function togglePriority(s: Selection, priority: Priority | null): Selection {
  if (priority === null) {
    return { ...s, priorities: [] };
  }
  const selected = s.priorities.includes(priority);
  return { ...s, priorities: PRIORITY_ORDER.filter((p) => (p === priority ? !selected : s.priorities.includes(p))) };
}

/** Monday 00:00 of the week of `now`, local time. */
const startOfWeek = (now: Date): Date => {
  const d = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  d.setDate(d.getDate() - ((d.getDay() + 6) % 7));
  return d;
};

/** Whether a card read from the server passes the filters the page applies itself: the search and two milestone filters. */
export function matchesSelection(item: KanbanItem, s: Selection, now: Date): boolean {
  const search = s.search.trim().toLowerCase();
  if (search !== '' && ![item.title, item.repository ?? '', item.change ?? ''].some((t) => t.toLowerCase().includes(search))) {
    return false;
  }
  const m = item.milestone;
  if (s.milestone === 'late') {
    return m?.late === true;
  }
  if (s.milestone === 'due-this-week') {
    if (m === null || m.dueOn === null || m.state === 'closed') return false;
    const start = startOfWeek(now);
    const end = new Date(start);
    end.setDate(end.getDate() + 7);
    return m.dueOn >= start && m.dueOn < end;
  }
  return true;
}

/** The lane of a card: its client, its repository, its milestone id or its priority; an empty key groups the cards without one. */
export function laneKeyOf(item: KanbanItem, lanes: Exclude<Lanes, 'none'>): string {
  switch (lanes) {
    case 'client':
      return item.client ?? '';
    case 'repository':
      return item.repository ?? '';
    case 'milestone':
      return item.milestone === null ? '' : String(item.milestone.id);
    case 'priority':
      return item.priority;
  }
}

/** A selection saved under a name, as the query of its URL. */
export interface SavedView {
  readonly name: string;
  readonly query: string;
}
