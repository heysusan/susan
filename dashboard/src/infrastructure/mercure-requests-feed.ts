import { mergeMap, type Observable, share } from 'rxjs';
import type { RealtimeConnection } from '../application/ports';
import type { RequestsFeed } from '../application/requests';

export class MalformedRequestMessageError extends Error {
  constructor(options?: { cause?: unknown }) {
    super('A realtime request message does not follow the AsyncAPI contract.', options);
    this.name = 'MalformedRequestMessageError';
  }
}

const REQUEST_EVENTS = ['request.opened', 'request.answered', 'request.overdue'];

/** Vrai pour un message de demande du contrat ; une erreur pour un message qui n'en suit aucun. */
export function isRequestMessage(data: string): boolean {
  let wire: unknown;
  try {
    wire = JSON.parse(data);
  } catch (cause) {
    throw new MalformedRequestMessageError({ cause });
  }
  const type = (wire as { type?: unknown } | null)?.type;
  if (typeof type !== 'string') {
    throw new MalformedRequestMessageError();
  }
  return REQUEST_EVENTS.includes(type);
}

/** Driven Adapter: the request messages of the shared Mercure connection described by api/asyncapi.yaml. */
export class MercureRequestsFeed implements RequestsFeed {
  private readonly stream: Observable<void>;

  constructor(
    realtime: RealtimeConnection,
    private readonly warn: (message: string, cause: unknown) => void = (m, c) => console.warn(m, c),
  ) {
    this.stream = realtime.messages().pipe(
      mergeMap((message) => (this.accepts(message.data) ? [undefined] : [])),
      share(),
    );
  }

  changes = (): Observable<void> => this.stream;

  private accepts(data: string): boolean {
    try {
      return isRequestMessage(data);
    } catch (error) {
      if (!(error instanceof MalformedRequestMessageError)) {
        throw error;
      }
      this.warn('Realtime message ignored.', error); // an invalid message does not cut the stream
      return false;
    }
  }
}
