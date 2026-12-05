import type { KanbanBoard, Milestone } from './kanban';

/** The milestones of one repository of a client, as the forge lists them. */
export interface RepositoryMilestones {
  readonly repository: string;
  readonly milestones: readonly Milestone[];
}

/**
 * An open milestone of a client. Forgejo holds a milestone per repository: the milestones of the same title in several
 * repositories of the client are one milestone of the client, with the ids of each and its earliest due date.
 */
export interface ClientMilestone {
  readonly title: string;
  readonly ids: readonly number[];
  readonly repositories: readonly string[];
  readonly dueOn: Date | null;
  /** One of its milestones is late. */
  readonly late: boolean;
}

/** Cards of a milestone in « Fait », over every card of it. */
export interface MilestoneProgress {
  readonly done: number;
  readonly total: number;
}

const dueTime = (d: Date | null): number => d?.getTime() ?? Infinity;

/** The open milestones of a client, one per title, by due date (none last), then by title. */
export function clientMilestonesOf(lists: readonly RepositoryMilestones[]): readonly ClientMilestone[] {
  const groups = new Map<string, ClientMilestone>();
  for (const { repository, milestones } of lists) {
    for (const m of milestones) {
      if (m.state !== 'open') continue;
      const g = groups.get(m.title);
      groups.set(
        m.title,
        g === undefined
          ? { title: m.title, ids: [m.id], repositories: [repository], dueOn: m.dueOn, late: m.late }
          : {
              title: m.title,
              ids: [...g.ids, m.id],
              repositories: g.repositories.includes(repository) ? g.repositories : [...g.repositories, repository],
              dueOn: dueTime(m.dueOn) < dueTime(g.dueOn) ? m.dueOn : g.dueOn,
              late: g.late || m.late,
            },
      );
    }
  }
  return [...groups.values()].sort((a, b) => dueTime(a.dueOn) - dueTime(b.dueOn) || a.title.localeCompare(b.title, 'fr'));
}

/** The progress of a milestone from the boards read for each of its ids: the totals of the columns, not the cards sent. */
export function progressOf(boards: readonly KanbanBoard[]): MilestoneProgress {
  let done = 0;
  let total = 0;
  for (const board of boards) {
    for (const column of board.columns) {
      total += column.total;
      if (column.id === 'done') done += column.total;
    }
  }
  return { done, total };
}
