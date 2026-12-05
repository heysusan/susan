import { BehaviorSubject, firstValueFrom, type Observable } from 'rxjs';
import { type ClientPage, type ClientQuery, clientsOverview, type ClientsOverview, type ClientSummary } from '../domain/clients';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { Clock } from './ports';

/** Reading the clients and marking the favorites. Every stream emits once then completes, or raises an error of `errors.ts`. */
export interface ClientsGateway {
  list(query: ClientQuery): Observable<ClientPage>;
  favorite(owner: string): Observable<void>;
  unfavorite(owner: string): Observable<void>;
}

/** Why a read or a mark failed, in the terms of the person. */
export type ClientsFailure = 'unreachable' | 'rejected';

export type ClientsView<T> =
  | { readonly kind: 'loading' }
  | { readonly kind: 'ready'; readonly value: T }
  | { readonly kind: 'failed'; readonly reason: ClientsFailure };

export interface ClientsState {
  readonly list: ClientsView<ClientPage>;
  readonly overview: ClientsView<ClientsOverview>;
}

/** `favorite` is the state the person asked for. */
export type FavoriteOutcome =
  | { readonly kind: 'done'; readonly favorite: boolean }
  | { readonly kind: 'failed'; readonly reason: ClientsFailure; readonly favorite: boolean };

/** The size of a page when the overview reads every client: the largest the server allows. */
const OVERVIEW_LIMIT = 100;

function failure(error: unknown): ClientsFailure {
  if (error instanceof GatewayRejectedError) {
    return 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // programming error: no misleading message, it goes up
}

/** The Clients page: a page of the clients for a query, the figures over every client, and the favorites. */
export class ClientDirectory {
  private readonly subject = new BehaviorSubject<ClientsState>({ list: { kind: 'loading' }, overview: { kind: 'loading' } });
  private reads = 0;

  constructor(private readonly gateway: ClientsGateway, private readonly clock: Clock) {}

  state$(): Observable<ClientsState> {
    return this.subject.asObservable();
  }

  /** Reads the page of `query`. Only the answer of the last call is kept. */
  async load(query: ClientQuery): Promise<void> {
    const read = ++this.reads;
    this.patch({ list: { kind: 'loading' } });
    let list: ClientsView<ClientPage>;
    try {
      list = { kind: 'ready', value: await firstValueFrom(this.gateway.list(query)) };
    } catch (error) {
      list = { kind: 'failed', reason: failure(error) };
    }
    if (read === this.reads) {
      this.patch({ list });
    }
  }

  /** Reads every client, a page of 100 after the other, then computes the figures. */
  async loadOverview(): Promise<void> {
    this.patch({ overview: { kind: 'loading' } });
    try {
      const clients: ClientSummary[] = [];
      for (let page = 1; ; page++) {
        const read = await firstValueFrom(this.gateway.list({ q: '', show: 'all', page, limit: OVERVIEW_LIMIT }));
        clients.push(...read.clients);
        if (read.clients.length === 0 || clients.length >= read.total) {
          break;
        }
      }
      this.patch({ overview: { kind: 'ready', value: clientsOverview(clients, this.clock.now()) } });
    } catch (error) {
      this.patch({ overview: { kind: 'failed', reason: failure(error) } });
    }
  }

  /** Marks or unmarks a client of the page at once; puts the mark back when the server fails. A client off the page is left as is. */
  async toggleFavorite(name: string): Promise<FavoriteOutcome | null> {
    const shown = this.subject.value.list;
    const target = shown.kind === 'ready' ? shown.value.clients.find((c) => c.name === name) : undefined;
    if (target === undefined) {
      return null;
    }
    const favorite = !target.favorite;
    this.mark(name, favorite);
    try {
      await firstValueFrom(favorite ? this.gateway.favorite(name) : this.gateway.unfavorite(name));
      return { kind: 'done', favorite };
    } catch (error) {
      const reason = failure(error);
      this.mark(name, !favorite);
      return { kind: 'failed', reason, favorite };
    }
  }

  private mark(name: string, favorite: boolean): void {
    const list = this.subject.value.list;
    if (list.kind !== 'ready') {
      return;
    }
    const clients = list.value.clients.map((c) => (c.name === name ? { ...c, favorite } : c));
    this.patch({ list: { kind: 'ready', value: { ...list.value, clients } } });
  }

  private patch(change: Partial<ClientsState>): void {
    this.subject.next({ ...this.subject.value, ...change });
  }
}
