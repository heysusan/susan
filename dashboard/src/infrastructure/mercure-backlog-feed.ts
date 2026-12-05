import { mergeMap, type Observable, share } from 'rxjs';
import type { BacklogEvent, BacklogFeed } from '../application/backlog';
import type { RealtimeConnection } from '../application/ports';
import type { StepStatus } from '../domain/run';

const STEP_STATUSES: readonly StepStatus[] = ['pending', 'running', 'completed', 'failed', 'unknown'];

export class MalformedBacklogMessageError extends Error {
  constructor(options?: { cause?: unknown }) {
    super('A realtime backlog message does not follow the AsyncAPI contract.', options);
    this.name = 'MalformedBacklogMessageError';
  }
}

/** The backlog event a message carries; null for another message of the hub; an error for a message that follows no contract. */
export function backlogEventOf(data: string): BacklogEvent | null {
  let wire: unknown;
  try {
    wire = JSON.parse(data);
  } catch (cause) {
    throw new MalformedBacklogMessageError({ cause });
  }
  const { type, runId, step, status } = (wire ?? {}) as { type?: unknown; runId?: unknown; step?: unknown; status?: unknown };
  if (typeof type !== 'string') {
    throw new MalformedBacklogMessageError();
  }
  if (type === 'item.status_changed') {
    return { type: 'item' };
  }
  if (type !== 'run.finished' && type !== 'run.started' && type !== 'step.changed') {
    return null;
  }
  if (typeof runId !== 'string') {
    throw new MalformedBacklogMessageError();
  }
  if (type !== 'step.changed') {
    return { type: 'run', runId };
  }
  if (typeof step !== 'string' || !STEP_STATUSES.includes(status as StepStatus)) {
    throw new MalformedBacklogMessageError();
  }
  return { type: 'step', runId, step, status: status as StepStatus };
}

/** Driven Adapter: the backlog messages of the shared Mercure connection described by api/asyncapi.yaml. */
export class MercureBacklogFeed implements BacklogFeed {
  private readonly stream: Observable<BacklogEvent>;

  constructor(
    realtime: RealtimeConnection,
    private readonly warn: (message: string, cause: unknown) => void = (m, c) => console.warn(m, c),
  ) {
    this.stream = realtime.messages().pipe(
      mergeMap((message) => {
        const event = this.eventOf(message.data);
        return event === null ? [] : [event];
      }),
      share(),
    );
  }

  changes = (): Observable<BacklogEvent> => this.stream;

  private eventOf(data: string): BacklogEvent | null {
    try {
      return backlogEventOf(data);
    } catch (error) {
      if (!(error instanceof MalformedBacklogMessageError)) {
        throw error;
      }
      this.warn('Realtime message ignored.', error); // an invalid message does not cut the stream
      return null;
    }
  }
}
