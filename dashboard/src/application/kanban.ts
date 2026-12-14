import type { Observable } from 'rxjs';
import type { Priority } from '../domain/backlog';
import type { KanbanBoard, KanbanFilter, KanbanItem, Milestone, SavedView } from '../domain/kanban';

/** A page of the items; `nextCursor` is null on the last page. */
export interface ItemPage {
  readonly items: readonly KanbanItem[];
  readonly nextCursor: string | null;
}

/** How current the milestones of a repository are, as the server read them from the forge. */
export interface MilestoneList {
  readonly milestones: readonly Milestone[];
  readonly state: 'fresh' | 'stale' | 'unavailable';
}

/**
 * Reading the kanban board and changing the priority or the milestone of a card. Every stream emits once then completes, or
 * raises an error of `errors.ts`: `GatewayRejectedError` carries the code of the Problem (`invalid_filter`, `invalid_cursor`,
 * `milestone_unknown`, `repository_not_found`, `invalid_item`).
 */
export interface KanbanGateway {
  /** The columns of the board, each with its total and its first `perColumn` cards (20 by default). */
  board(filter: KanbanFilter, perColumn?: number): Observable<KanbanBoard>;
  items(filter: KanbanFilter, page: { readonly limit: number; readonly cursor: string | null }): Observable<ItemPage>;
  /** The milestones of a repository, `owner/repo`, by due date. */
  milestones(repository: string): Observable<MilestoneList>;
  setPriority(itemId: string, priority: Priority): Observable<KanbanItem>;
  /** Attaches the item to a milestone of its repository, or detaches it with null. */
  setMilestone(itemId: string, milestone: number | null): Observable<KanbanItem>;
}

/** The views of the board page saved under a name. `save` returns false when the views could not be kept beyond the page. */
export interface ViewStore {
  load(): readonly SavedView[];
  save(views: readonly SavedView[]): boolean;
}
