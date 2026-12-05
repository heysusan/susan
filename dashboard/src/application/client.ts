import { BehaviorSubject, firstValueFrom, type Observable } from 'rxjs';
import { clientMilestonesOf, progressOf, type ClientMilestone, type MilestoneProgress, type RepositoryMilestones } from '../domain/client';
import type { ClientSummary } from '../domain/clients';
import type { ForgeRepository } from '../domain/repositories';
import type { ClientsFailure, ClientsGateway } from './clients';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { KanbanGateway } from './kanban';

/** The repositories of an owner, and how current the list of the forge is: `unavailable` when it was never read. */
export interface OwnerRepositories {
  readonly repositories: readonly ForgeRepository[];
  readonly state: 'fresh' | 'stale' | 'unavailable';
}

/** Reading the repositories of one owner. The stream emits once then completes, or raises an error of `errors.ts`. */
export interface OwnerRepositoriesGateway {
  ofOwner(owner: string): Observable<OwnerRepositories>;
}

/** An open milestone of the client, with its progress; null when the board of the milestone could not be read. */
export interface ClientMilestoneView extends ClientMilestone {
  readonly progress: MilestoneProgress | null;
}

export interface ClientFolder {
  /** The name of the client as the server writes it. */
  readonly name: string;
  readonly kind: ClientSummary['kind'];
  /** Full names of its repositories, `owner/repo`. */
  readonly repositories: readonly string[];
  readonly repositoryCount: number;
  readonly openCards: number;
  readonly milestones: readonly ClientMilestoneView[];
  /** Repositories whose milestones could not be read. */
  readonly unreadMilestones: readonly string[];
}

/**
 * `unknown`: no client has this name and the forge was read. `unlisted`: no client has this name, but the list of the forge
 * was never read, so the name may still be a client.
 */
export type ClientProfileView =
  | { readonly kind: 'loading' }
  | { readonly kind: 'ready'; readonly value: ClientFolder }
  | { readonly kind: 'unknown' }
  | { readonly kind: 'unlisted' }
  | { readonly kind: 'failed'; readonly reason: ClientsFailure };

/** The largest page of the clients the server allows. */
const SEARCH_LIMIT = 100;

const isGatewayError = (e: unknown): boolean => e instanceof GatewayRejectedError || e instanceof GatewayUnreachableError;

/** The page of a client: who it is, its repositories, its open milestones and their progress. */
export class ClientProfile {
  private readonly subject = new BehaviorSubject<ClientProfileView>({ kind: 'loading' });
  private reads = 0;

  constructor(
    private readonly clients: Pick<ClientsGateway, 'list'>,
    private readonly repositories: OwnerRepositoriesGateway,
    private readonly kanban: Pick<KanbanGateway, 'board' | 'milestones'>,
  ) {}

  state$(): Observable<ClientProfileView> {
    return this.subject.asObservable();
  }

  /** Reads the client `owner`, without case. Only the answer of the last call is kept. */
  async load(owner: string): Promise<void> {
    const read = ++this.reads;
    this.subject.next({ kind: 'loading' });
    let view: ClientProfileView;
    try {
      view = await this.read(owner);
    } catch (error) {
      if (!isGatewayError(error)) {
        throw error; // programming error: no misleading message, it goes up
      }
      view = { kind: 'failed', reason: error instanceof GatewayRejectedError ? 'rejected' : 'unreachable' };
    }
    if (read === this.reads) {
      this.subject.next(view);
    }
  }

  private async read(owner: string): Promise<ClientProfileView> {
    const [summary, owned] = await Promise.all([this.summaryOf(owner), firstValueFrom(this.repositories.ofOwner(owner))]);
    const repositories = owned.repositories.map((r) => r.fullName);
    if (summary === null && repositories.length === 0) {
      return { kind: owned.state === 'unavailable' ? 'unlisted' : 'unknown' };
    }
    const name = summary?.name ?? owned.repositories[0]!.owner;
    const lists = await Promise.all(repositories.map((r) => this.milestonesOf(r)));
    const milestones = await Promise.all(
      clientMilestonesOf(lists.filter((l): l is RepositoryMilestones => l !== null)).map(async (m) => ({ ...m, progress: await this.progress(name, m) })),
    );
    return {
      kind: 'ready',
      value: {
        name,
        kind: summary?.kind ?? null,
        repositories,
        repositoryCount: summary?.repositories ?? repositories.length,
        openCards: summary?.openCards ?? 0,
        milestones,
        unreadMilestones: repositories.filter((_, i) => lists[i] === null),
      },
    };
  }

  /** The client named `owner`, without case: the search by name holds every name that contains it, page after page. */
  private async summaryOf(owner: string): Promise<ClientSummary | null> {
    let seen = 0;
    for (let page = 1; ; page++) {
      const read = await firstValueFrom(this.clients.list({ q: owner, show: 'all', page, limit: SEARCH_LIMIT }));
      const found = read.clients.find((c) => c.name.toLowerCase() === owner.toLowerCase());
      seen += read.clients.length;
      if (found !== undefined) return found;
      if (read.clients.length === 0 || seen >= read.total) return null;
    }
  }

  private async milestonesOf(repository: string): Promise<RepositoryMilestones | null> {
    try {
      return { repository, milestones: (await firstValueFrom(this.kanban.milestones(repository))).milestones };
    } catch (error) {
      if (!isGatewayError(error)) throw error;
      return null;
    }
  }

  /** The totals of the board of the client for each milestone of the group: one card per column is enough to read them. */
  private async progress(client: string, m: ClientMilestone): Promise<MilestoneProgress | null> {
    try {
      const boards = await Promise.all(
        m.ids.map((id) => firstValueFrom(this.kanban.board({ clients: [client], repositories: [], priorities: [], milestone: id }, 1))),
      );
      return progressOf(boards);
    } catch (error) {
      if (!isGatewayError(error)) throw error;
      return null;
    }
  }
}
