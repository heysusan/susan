import type { Observable } from 'rxjs';
import type { AgentRequest } from '../domain/agent-request';
import type { Run, RunEvent, Source } from '../domain/run';

/** Lecture de l'API. Chaque flux émet une fois puis se termine, ou lève une erreur de `errors.ts`. */
/** A page of runs and the total number of runs that the API holds, which can exceed the page. */
export interface RunList {
  readonly runs: readonly Run[];
  readonly total: number;
}

export interface RunsGateway {
  list(): Observable<RunList>;
  get(id: string): Observable<Run>;
  source(): Observable<Source>;
}

export type ConnectionState = 'idle' | 'connecting' | 'connected' | 'reconnecting';

/**
 * Run events in real time. The streams share the page's realtime connection, opened with the
 * first subscriber and closed when the last one leaves.
 */
export interface RunFeed {
  all(): Observable<RunEvent>;
  run(id: string): Observable<RunEvent>;
  connection(): Observable<ConnectionState>;
}

/** The single realtime connection of a page: messages of the contract and connection state. */
export interface RealtimeConnection {
  messages(): Observable<{ readonly data: string }>;
  connection(): Observable<ConnectionState>;
}

/** Lecture de toutes les demandes, ouvertes et répondues, pour les joindre aux runs. Émet une fois, ou lève une erreur de `errors.ts`. */
export interface RunRequestsGateway {
  listAll(): Observable<readonly AgentRequest[]>;
}

/** L'heure courante : la durée d'un run ou d'une étape en cours se mesure jusqu'à elle. */
export interface Clock {
  now(): Date;
}
