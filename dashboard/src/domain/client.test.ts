import { clientMilestonesOf, progressOf } from './client';
import type { KanbanBoard, Milestone } from './kanban';

const milestone = (id: number, title: string, over: Partial<Milestone> = {}): Milestone => ({
  id, title, dueOn: null, state: 'open', late: false, ...over,
});

describe('Milestones of a client', () => {
  it('keeps the open milestones, one per title across the repositories, by due date then title', () => {
    const groups = clientMilestonesOf([
      { repository: 'acme/api', milestones: [milestone(1, 'v2', { dueOn: new Date('2026-12-10T00:00:00Z') }), milestone(2, 'Vieux', { state: 'closed' }), milestone(5, 'Sans date')] },
      { repository: 'acme/web', milestones: [milestone(3, 'v2', { dueOn: new Date('2026-12-02T00:00:00Z'), late: true }), milestone(4, 'Lancement', { dueOn: new Date('2026-12-05T00:00:00Z') })] },
    ]);
    expect(groups.map((g) => g.title)).toEqual(['v2', 'Lancement', 'Sans date']);
    expect(groups[0]).toEqual({ title: 'v2', ids: [1, 3], repositories: ['acme/api', 'acme/web'], dueOn: new Date('2026-12-02T00:00:00Z'), late: true });
    expect(groups[2]!.dueOn).toBeNull();
  });

  it('gives no milestone for repositories without open ones', () => {
    expect(clientMilestonesOf([{ repository: 'acme/api', milestones: [milestone(2, 'Vieux', { state: 'closed' })] }])).toEqual([]);
  });
});

describe('Progress of a milestone', () => {
  const board = (done: number, other: number): KanbanBoard => ({
    clients: [],
    columns: [
      { id: 'idea', total: other, cards: [] },
      { id: 'in-progress', total: 0, cards: [] },
      { id: 'done', total: done, cards: [] },
    ],
  });

  it('counts the cards of « Fait » over every card, summed over the boards of the milestone', () => {
    expect(progressOf([board(2, 3), board(1, 0)])).toEqual({ done: 3, total: 6 });
    expect(progressOf([])).toEqual({ done: 0, total: 0 });
  });
});
