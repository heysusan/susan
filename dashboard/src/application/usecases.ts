import { catchError, concat, concatMap, defer, filter, forkJoin, map, merge, type Observable, of, pairwise, scan, startWith, switchMap, tap } from 'rxjs';
import type { AgentRequest } from '../domain/agent-request';
import { applyToRun, applyToRuns, type Run, type RunEvent, type Source, withRequests } from '../domain/run';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from './errors';
import type { ConnectionState, RunFeed, RunList, RunRequestsGateway, RunsGateway } from './ports';

/** Pourquoi un chargement a échoué, dans les termes de l'utilisateur. */
export type LoadFailure = 'unreachable' | 'rejected' | 'not-found';

export type View<T> =
  | { readonly kind: 'loading' }
  | { readonly kind: 'ready'; readonly value: T }
  | { readonly kind: 'failed'; readonly reason: LoadFailure };

const loading = { kind: 'loading' } as const;

function failure(error: unknown): LoadFailure {
  if (error instanceof RunNotFoundError) {
    return 'not-found';
  }
  if (error instanceof GatewayRejectedError) {
    return 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // erreur de programmation : pas de message trompeur, elle remonte
}

function toView<T>(state$: Observable<T>): Observable<View<T>> {
  return state$.pipe(
    map((value): View<T> => ({ kind: 'ready', value })),
    catchError((error: unknown) => of<View<T>>({ kind: 'failed', reason: failure(error) })),
    startWith<View<T>>(loading),
  );
}

/** Les demandes, toutes ou aucune : sans elles, les runs gardent leur statut d'origine, l'échec de cette lecture ne masque rien. */
function tolerant(requests: RunRequestsGateway): Observable<readonly AgentRequest[]> {
  return requests.listAll().pipe(
    catchError((error: unknown) => {
      failure(error);
      return of<readonly AgentRequest[]>([]);
    }),
  );
}

type Sync<S, E> =
  | { readonly kind: 'read' }
  | { readonly kind: 'event'; readonly event: E }
  | { readonly kind: 'snapshot'; readonly snapshot: S }
  | { readonly kind: 'stale' };

interface Synced<S, E> {
  readonly current: S | undefined;
  /** Events received while a read is under way, replayed on its snapshot; `null` outside a read. */
  readonly pending: readonly E[] | null;
  /** What produced the last change, `null` when nothing changed. */
  readonly changed: Origin | null;
}

/** What produced an emission: an HTTP read (load, read again after a cut) or a realtime event. */
export type Origin = 'read' | 'event';

interface Emitted<S> {
  readonly value: S;
  readonly origin: Origin;
}

function step<S, E>(apply: (state: S, event: E) => S) {
  return (s: Synced<S, E>, action: Sync<S, E>): Synced<S, E> => {
    switch (action.kind) {
      case 'read':
        return { current: s.current, pending: s.pending ?? [], changed: null };
      case 'event':
        return s.pending !== null
          ? { current: s.current, pending: [...s.pending, action.event], changed: null }
          : { current: apply(s.current as S, action.event), pending: null, changed: 'event' };
      case 'snapshot':
        return { current: (s.pending ?? []).reduce(apply, action.snapshot), pending: null, changed: 'read' };
      case 'stale':
        return { current: (s.pending ?? []).reduce(apply, s.current as S), pending: null, changed: 'read' };
    }
  };
}

/**
 * A snapshot read over HTTP, then kept up to date by the feed, which is opened before the first read.
 * The snapshot is read again when the connection comes back (reconnecting, then connected): the events
 * received during a read are replayed on its snapshot. A failed first read fails the stream; a failed
 * later read keeps the current state.
 */
function synced<S, E>(read: (first: boolean) => Observable<S>, events$: Observable<E>, states$: Observable<ConnectionState>, apply: (state: S, event: E) => S): Observable<Emitted<S>> {
  const back$ = states$.pipe(pairwise(), filter(([before, now]) => before === 'reconnecting' && now === 'connected'));
  const reads$ = concat(of(true), back$.pipe(map(() => false))).pipe(
    switchMap((first) => concat(
      of<Sync<S, E>>({ kind: 'read' }),
      read(first).pipe(
        map((snapshot): Sync<S, E> => ({ kind: 'snapshot', snapshot })),
        catchError((error: unknown) => {
          if (first) {
            throw error;
          }
          failure(error);
          return of<Sync<S, E>>({ kind: 'stale' });
        }),
      ),
    )),
  );
  return merge(events$.pipe(map((event): Sync<S, E> => ({ kind: 'event', event }))), reads$).pipe(
    scan(step(apply), { current: undefined, pending: [], changed: null } as Synced<S, E>),
    filter((s) => s.changed !== null),
    map((s): Emitted<S> => ({ value: s.current as S, origin: s.changed as Origin })),
  );
}

/** The list of runs shown, the total of the API, and what produced this emission. */
export interface ShownRuns {
  readonly runs: readonly Run[];
  readonly total: number;
  readonly origin: Origin;
}

export class ShowRuns {
  constructor(private readonly gateway: RunsGateway, private readonly feed: RunFeed, private readonly requests: RunRequestsGateway) {}

  /**
   * La liste chargée avec la demande de chaque run, puis tenue à jour par le flux, et relue au retour de la connexion.
   * Les demandes ne sont lues qu'au premier chargement : un run qui démarre ensuite n'en a pas encore.
   */
  execute(): Observable<View<ShownRuns>> {
    return toView(defer(() => {
      let requests: readonly AgentRequest[] = [];
      const read = (first: boolean) => (first
        ? forkJoin([this.gateway.list(), tolerant(this.requests)]).pipe(tap(([, all]) => (requests = all)), map(([list]) => list))
        : this.gateway.list()).pipe(map((list): RunList => ({ runs: withRequests(list.runs, requests), total: list.total })));
      const apply = (list: RunList, event: RunEvent): RunList => ({ runs: applyToRuns(list.runs, event), total: list.total });
      return synced(read, this.feed.all(), this.feed.connection(), apply).pipe(map(({ value, origin }): ShownRuns => ({ ...value, origin })));
    }));
  }
}

/** Un run suivi et les demandes qu'il a déposées, de quoi construire son journal. */
export interface FollowedRun {
  readonly run: Run;
  readonly requests: readonly AgentRequest[];
}

export class FollowRun {
  constructor(private readonly gateway: RunsGateway, private readonly feed: RunFeed, private readonly requests: RunRequestsGateway) {}

  /** Le run et ses demandes, lues une fois au chargement, puis le run tenu à jour par le flux et relu au retour de la connexion. */
  execute(id: string): Observable<View<FollowedRun>> {
    return toView(defer(() => {
      let requests: readonly AgentRequest[] = [];
      const read = (first: boolean) => (first
        ? forkJoin([this.gateway.get(id), tolerant(this.requests)]).pipe(tap(([, all]) => (requests = all.filter((r) => r.runId === id))), map(([run]) => run))
        : this.gateway.get(id));
      const events$ = this.feed.run(id).pipe(
        // une étape en échec et la fin du run apportent ce que les événements ne portent pas : la sortie de l'étape et le push
        concatMap((event) => (event.type === 'run.finished' || (event.type === 'step.changed' && event.status === 'failed')
          ? this.gateway.get(id).pipe(
            map((fresh) => ({ fresh: fresh as Run | null, event })),
            // le détail illisible laisse le run tel que l'événement le change : la page reste à jour, sans la sortie
            catchError(() => of({ fresh: null as Run | null, event })),
          )
          : of({ fresh: null as Run | null, event }))),
      );
      const apply = (run: Run, { fresh, event }: { fresh: Run | null; event: RunEvent }) => applyToRun(fresh ?? run, event);
      return synced(read, events$, this.feed.connection(), apply).pipe(map(({ value: run }): FollowedRun => ({ run, requests })));
    }));
  }
}

export interface SourceView {
  readonly source: Source | null;
  readonly connection: ConnectionState;
}

export class WatchSource {
  constructor(private readonly gateway: RunsGateway, private readonly feed: RunFeed) {}

  /** État de la source, relu à chaque changement de connexion ; `null` quand l'API ne répond pas. */
  execute(): Observable<SourceView> {
    return this.feed.connection().pipe(
      switchMap((connection) =>
        this.gateway.source().pipe(
          map((source): SourceView => ({ source, connection })),
          catchError((error: unknown) => {
            failure(error);
            return of<SourceView>({ source: null, connection });
          }),
        ),
      ),
    );
  }
}
