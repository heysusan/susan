/** Which clients the Clients page lists: with an open card, the favorites, with a run failed or lost over 24 hours, or all. */
export type ClientShow = 'active' | 'favorites' | 'failed' | 'all';

export interface ClientMilestone {
  readonly repository: string;
  readonly id: number;
  readonly title: string;
  readonly dueOn: Date;
  readonly late: boolean;
}

/** A client: an owner of repositories of the forge, and what waits on it. */
export interface ClientSummary {
  readonly name: string;
  /** Null when the forge did not tell. */
  readonly kind: 'user' | 'organization' | null;
  readonly favorite: boolean;
  readonly repositories: number;
  readonly openCards: number;
  /** Open cards whose last run failed, or that hold a question, a pull request to review, or a run to launch. */
  readonly awaitingYou: number;
  /** Runs of its items failed or lost over the last 24 hours. */
  readonly failedRuns24h: number;
  readonly nextMilestone: ClientMilestone | null;
  readonly lastActivity: Date | null;
}

const SHOWS: readonly string[] = ['active', 'favorites', 'failed', 'all'] satisfies readonly ClientShow[];

export const isClientShow = (value: string | null): value is ClientShow => value !== null && SHOWS.includes(value);

export interface ClientQuery {
  readonly q: string;
  readonly show: ClientShow;
  readonly page: number;
  /** Clients per page; the server default (10) when absent. */
  readonly limit?: number;
}

export interface ClientPage {
  readonly clients: readonly ClientSummary[];
  readonly total: number;
  readonly page: number;
  readonly limit: number;
}

/** The number of pages of a list, one at least so that an empty list still shows page 1. */
export const pageCount = (page: Pick<ClientPage, 'total' | 'limit'>): number => Math.max(1, Math.ceil(page.total / page.limit));

/** Figures over every client of the forge. */
export interface ClientsOverview {
  readonly clients: number;
  readonly repositories: number;
  /** Clients with an activity over the last 30 days. */
  readonly active30d: number;
  readonly awaitingYou: number;
  readonly failedRuns24h: number;
  /** Clients with at least one run failed or lost over the last 24 hours. */
  readonly failingClients: number;
  /** Clients whose next milestone is late: the server tells only the next milestone of each client, so a lower bound. */
  readonly lateMilestones: number;
}

const ACTIVE_SPAN_MS = 30 * 86_400_000;

export function clientsOverview(clients: readonly ClientSummary[], now: Date): ClientsOverview {
  const since = now.getTime() - ACTIVE_SPAN_MS;
  const count = (keep: (c: ClientSummary) => boolean): number => clients.filter(keep).length;
  const sum = (of: (c: ClientSummary) => number): number => clients.reduce((total, c) => total + of(c), 0);
  return {
    clients: clients.length,
    repositories: sum((c) => c.repositories),
    active30d: count((c) => c.lastActivity !== null && c.lastActivity.getTime() >= since),
    awaitingYou: sum((c) => c.awaitingYou),
    failedRuns24h: sum((c) => c.failedRuns24h),
    failingClients: count((c) => c.failedRuns24h > 0),
    lateMilestones: count((c) => c.nextMilestone?.late === true),
  };
}
