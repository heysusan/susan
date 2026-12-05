import { filter, map, mergeMap, type Observable, share } from 'rxjs';
import type { ConnectionState, RealtimeConnection, RunFeed } from '../application/ports';
import type { RunEvent, RunStatus, StepStatus } from '../domain/run';

/** Message du canal, tel que décrit par api/asyncapi.yaml. */
type Wire =
  | { type: 'run.started'; runId: string; workflow: string; project?: string; workflowReadable?: boolean; at: string }
  | { type: 'step.changed'; runId: string; step: string; status: StepStatus; at: string }
  | { type: 'run.finished'; runId: string; status: RunStatus; at: string };

export class MalformedMessageError extends Error {
  constructor(options?: { cause?: unknown }) {
    super('A realtime message does not follow the AsyncAPI contract.', options);
    this.name = 'MalformedMessageError';
  }
}

export function parseMessage(data: string): RunEvent {
  let wire: Wire;
  try {
    wire = JSON.parse(data) as Wire;
  } catch (cause) {
    throw new MalformedMessageError({ cause });
  }
  const at = new Date(wire?.at);
  if (typeof wire?.runId !== 'string' || Number.isNaN(at.getTime())) {
    throw new MalformedMessageError();
  }
  switch (wire.type) {
    case 'run.started':
      return { type: wire.type, runId: wire.runId, workflow: wire.workflow, ...(typeof wire.project === 'string' ? { project: wire.project } : {}), workflowReadable: wire.workflowReadable === true, at };
    case 'step.changed':
      return { type: wire.type, runId: wire.runId, step: wire.step, status: wire.status, at };
    case 'run.finished':
      return { type: wire.type, runId: wire.runId, status: wire.status, at };
    default:
      throw new MalformedMessageError();
  }
}

export interface EventSourceLike {
  readyState: number;
  onopen: ((e: Event) => void) | null;
  onerror: ((e: Event) => void) | null;
  addEventListener(type: 'message', listener: (e: MessageEvent<string>) => void): void;
  close(): void;
}
export type EventSourceFactory = (url: string) => EventSourceLike;

const RUN_TYPES = ['run.started', 'step.changed', 'run.finished'];

/** True for a message of the `/runs` topic; the connection has already dropped what is not JSON. */
function isRunMessage(data: string): boolean {
  let type: unknown;
  try {
    type = (JSON.parse(data) as { type?: unknown } | null)?.type;
  } catch {
    return false; // not JSON: the connection has already warned about it
  }
  return typeof type === 'string' && RUN_TYPES.includes(type);
}

/** Driven Adapter: the run events of the shared Mercure connection described by api/asyncapi.yaml. */
export class MercureFeed implements RunFeed {
  private readonly events: Observable<RunEvent>;

  constructor(
    private readonly realtime: RealtimeConnection,
    private readonly warn: (message: string, cause: unknown) => void = (m, c) => console.warn(m, c),
  ) {
    this.events = realtime.messages().pipe(
      map((message) => message.data),
      filter(isRunMessage),
      mergeMap((data) => this.decode(data)),
      share(),
    );
  }

  all = (): Observable<RunEvent> => this.events;

  run = (id: string): Observable<RunEvent> => this.events.pipe(filter((event) => event.runId === id));

  connection = (): Observable<ConnectionState> => this.realtime.connection();

  private decode(data: string): RunEvent[] {
    try {
      return [parseMessage(data)];
    } catch (error) {
      if (!(error instanceof MalformedMessageError)) {
        throw error;
      }
      this.warn('Realtime message ignored.', error); // an invalid message does not cut the stream
      return [];
    }
  }
}
