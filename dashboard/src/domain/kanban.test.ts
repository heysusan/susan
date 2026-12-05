import type { BacklogItem } from './backlog';
import {
  DEFAULT_SELECTION,
  filterOfSelection,
  filterParams,
  laneKeyOf,
  lastRunOfCard,
  matchesSelection,
  NO_FILTER,
  clientSelection,
  clientSelectionParams,
  parseSelection,
  selectionParams,
  toggleClient,
  togglePriority,
  type KanbanItem,
  type Milestone,
  type Selection,
} from './kanban';

describe('Last run of a card of the board', () => {
  it('reads no run as none', () => {
    expect(lastRunOfCard(null)).toEqual({ kind: 'none' });
  });

  it('reads a listed run with its status', () => {
    expect(lastRunOfCard({ id: 'run-1', status: 'running', cause: null, progress: null })).toEqual({ kind: 'listed', id: 'run-1', status: 'running' });
  });

  it('reads a run the server does not list as not found', () => {
    expect(lastRunOfCard({ id: 'run-2', status: null, cause: null, progress: null })).toEqual({ kind: 'not-found', id: 'run-2' });
  });
});

describe('Filters of the board', () => {
  it('gives no parameter without filter', () => {
    expect(filterParams(NO_FILTER)).toEqual([]);
  });

  it('repeats the clients, the repositories and the priorities, then gives the milestone', () => {
    expect(
      filterParams({ clients: ['acme', 'gregory'], repositories: ['acme/site'], priorities: ['P0', 'P1'], milestone: 'none' }),
    ).toEqual([
      ['client', 'acme'],
      ['client', 'gregory'],
      ['repository', 'acme/site'],
      ['priority', 'P0'],
      ['priority', 'P1'],
      ['milestone', 'none'],
    ]);
    expect(filterParams({ ...NO_FILTER, milestone: 12 })).toEqual([['milestone', '12']]);
  });

  it('adds a client to the selection, and removes it without case when it is there', () => {
    const one = toggleClient(NO_FILTER, 'acme');
    expect(one.clients).toEqual(['acme']);
    expect(toggleClient(one, 'gregory').clients).toEqual(['acme', 'gregory']);
    expect(toggleClient(toggleClient(one, 'gregory'), 'ACME').clients).toEqual(['gregory']);
    expect(NO_FILTER.clients).toEqual([]);
  });
});

const milestone = (over: Partial<Milestone> = {}): Milestone => ({ id: 4, title: 'v1', dueOn: null, state: 'open', late: false, ...over });
const kanbanItem = (over: Partial<KanbanItem> = {}): KanbanItem => ({
  id: 'i-1', type: 'Task', title: 'Export CSV', description: '', priority: 'P2', project: 'acme/site', change: 'feat-export-csv',
  status: 'backlog', blocked: false, runs: [], progress: null, repository: 'acme/site', client: 'acme', milestone: null, buildBranch: null,
  ...over,
} satisfies BacklogItem & Partial<KanbanItem>);

describe('Selection of the board page', () => {
  it('reads the clients, the priorities, the milestone, the lanes and the search from the query', () => {
    const s = parseSelection(new URLSearchParams('client=acme&client=gregory&priority=P0&priority=P9&milestone=late&lanes=client&q=csv'));
    expect(s).toEqual({ clients: ['acme', 'gregory'], priorities: ['P0'], milestone: 'late', lanes: 'client', search: 'csv' });
  });

  it('reads a milestone id and none, and ignores an unknown milestone or lanes value', () => {
    expect(parseSelection(new URLSearchParams('milestone=12')).milestone).toBe(12);
    expect(parseSelection(new URLSearchParams('milestone=none')).milestone).toBe('none');
    expect(parseSelection(new URLSearchParams('milestone=soon&lanes=team'))).toEqual(DEFAULT_SELECTION);
  });

  it('writes back only what differs from the default, in a stable order', () => {
    const s: Selection = { clients: ['acme', 'b'], priorities: ['P1'], milestone: 'due-this-week', lanes: 'priority', search: ' csv ' };
    expect(selectionParams(s).toString()).toBe('client=acme&client=b&priority=P1&milestone=due-this-week&lanes=priority&q=csv');
    expect(selectionParams(DEFAULT_SELECTION).toString()).toBe('');
    expect(parseSelection(selectionParams(s))).toEqual({ ...s, search: 'csv' });
  });

  it('sends the milestone id or none to the server, and nothing for the milestones filtered in the page', () => {
    const base = { ...DEFAULT_SELECTION, clients: ['acme'], priorities: ['P0' as const] };
    expect(filterOfSelection({ ...base, milestone: 7 })).toEqual({ clients: ['acme'], repositories: [], priorities: ['P0'], milestone: 7 });
    expect(filterOfSelection({ ...base, milestone: 'none' }).milestone).toBe('none');
    expect(filterOfSelection({ ...base, milestone: 'late' }).milestone).toBeNull();
    expect(filterOfSelection({ ...base, milestone: 'due-this-week' }).milestone).toBeNull();
  });

  it('adds a priority, removes it when selected, and clears them all with null', () => {
    const s = togglePriority(DEFAULT_SELECTION, 'P1');
    expect(s.priorities).toEqual(['P1']);
    expect(togglePriority(s, 'P0').priorities).toEqual(['P0', 'P1']);
    expect(togglePriority(s, 'P1').priorities).toEqual([]);
    expect(togglePriority(s, null).priorities).toEqual([]);
  });
});

describe('Filters applied by the page', () => {
  const now = new Date('2026-11-25T10:00:00'); // a Wednesday

  it('keeps a card whose title, repository or change holds the search, without case', () => {
    const card = kanbanItem();
    expect(matchesSelection(card, { ...DEFAULT_SELECTION, search: 'export' }, now)).toBe(true);
    expect(matchesSelection(card, { ...DEFAULT_SELECTION, search: 'ACME/S' }, now)).toBe(true);
    expect(matchesSelection(card, { ...DEFAULT_SELECTION, search: 'feat-export' }, now)).toBe(true);
    expect(matchesSelection(card, { ...DEFAULT_SELECTION, search: 'billing' }, now)).toBe(false);
  });

  it('keeps a late milestone under « late »', () => {
    expect(matchesSelection(kanbanItem({ milestone: milestone({ late: true }) }), { ...DEFAULT_SELECTION, milestone: 'late' }, now)).toBe(true);
    expect(matchesSelection(kanbanItem({ milestone: milestone() }), { ...DEFAULT_SELECTION, milestone: 'late' }, now)).toBe(false);
    expect(matchesSelection(kanbanItem(), { ...DEFAULT_SELECTION, milestone: 'late' }, now)).toBe(false);
  });

  it('keeps a milestone due from Monday to Sunday of the current week under « due-this-week »', () => {
    const due = (d: string) => kanbanItem({ milestone: milestone({ dueOn: new Date(d) }) });
    const week = { ...DEFAULT_SELECTION, milestone: 'due-this-week' as const };
    expect(matchesSelection(due('2026-11-23T00:00:00'), week, now)).toBe(true);
    expect(matchesSelection(due('2026-11-29T23:00:00'), week, now)).toBe(true);
    expect(matchesSelection(due('2026-11-30T00:00:00'), week, now)).toBe(false);
    expect(matchesSelection(due('2026-11-22T23:00:00'), week, now)).toBe(false);
    expect(matchesSelection(kanbanItem({ milestone: milestone({ dueOn: new Date('2026-11-26T00:00:00'), state: 'closed' }) }), week, now)).toBe(false);
    expect(matchesSelection(kanbanItem(), week, now)).toBe(false);
  });

  it('leaves the filters the server applies to the server', () => {
    expect(matchesSelection(kanbanItem({ client: 'other', priority: 'P3' }), { ...DEFAULT_SELECTION, clients: ['acme'], priorities: ['P0'], milestone: 3 }, now)).toBe(true);
  });
});

describe('Lanes of the board', () => {
  it('keys a card by its client, its milestone or its priority, and by an empty key without one', () => {
    const card = kanbanItem({ milestone: milestone({ id: 9 }) });
    expect(laneKeyOf(card, 'client')).toBe('acme');
    expect(laneKeyOf(card, 'milestone')).toBe('9');
    expect(laneKeyOf(card, 'priority')).toBe('P2');
    expect(laneKeyOf(kanbanItem({ client: null }), 'client')).toBe('');
    expect(laneKeyOf(kanbanItem(), 'milestone')).toBe('');
  });
});

describe('Repository lanes', () => {
  it('keys a card by its repository, and by an empty key without one', () => {
    expect(laneKeyOf(kanbanItem(), 'repository')).toBe('acme/site');
    expect(laneKeyOf(kanbanItem({ repository: null }), 'repository')).toBe('');
  });

  it('reads and writes the repository lanes in the query of the board', () => {
    expect(parseSelection(new URLSearchParams('lanes=repository')).lanes).toBe('repository');
    expect(selectionParams({ ...DEFAULT_SELECTION, lanes: 'repository' }).toString()).toBe('lanes=repository');
  });
});

describe('Selection of the page of a client', () => {
  it('fixes the client to the owner, ignores any client of the query, and groups by repository by default', () => {
    const s = clientSelection(new URLSearchParams('owner=acme&client=beta&priority=P1'), 'acme');
    expect(s).toEqual({ ...DEFAULT_SELECTION, clients: ['acme'], priorities: ['P1'], lanes: 'repository' });
  });

  it('keeps « none » and the milestone lanes read from the query', () => {
    expect(clientSelection(new URLSearchParams('owner=acme&lanes=none'), 'acme').lanes).toBe('none');
    expect(clientSelection(new URLSearchParams('owner=acme&lanes=milestone'), 'acme').lanes).toBe('milestone');
  });

  it('writes the owner first, then the selection without its clients, and « none » explicitly', () => {
    const s: Selection = { clients: ['acme'], priorities: ['P0'], milestone: 7, lanes: 'none', search: 'csv' };
    expect(clientSelectionParams(s, 'acme').toString()).toBe('owner=acme&priority=P0&milestone=7&lanes=none&q=csv');
    expect(clientSelectionParams({ ...DEFAULT_SELECTION, clients: ['acme'], lanes: 'repository' }, 'acme').toString()).toBe('owner=acme');
  });

  it('reads back what it writes', () => {
    for (const lanes of ['none', 'repository', 'milestone'] as const) {
      const s: Selection = { clients: ['acme'], priorities: ['P2'], milestone: 'late', lanes, search: '' };
      expect(clientSelection(clientSelectionParams(s, 'acme'), 'acme')).toEqual(s);
    }
  });
});
