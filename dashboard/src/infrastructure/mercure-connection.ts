import { BehaviorSubject, distinctUntilChanged, Observable, share } from 'rxjs';
import type { ConnectionState, RealtimeConnection } from '../application/ports';
import { type EventSourceFactory, type EventSourceLike, MalformedMessageError } from './mercure-feed';
import { isRequestMessage } from './mercure-requests-feed';

const CLOSED = 2;
const TOPICS = ['/runs', '/requests', '/items'];
const KNOWN_TYPES = ['run.started', 'step.changed', 'run.finished', 'item.status_changed'];

/** Driven Adapter: the single connection of a page to the Mercure hub described by api/asyncapi.yaml. */
export class MercureConnection implements RealtimeConnection {
  private readonly state = new BehaviorSubject<ConnectionState>('idle');
  private readonly stream: Observable<MessageEvent<string>>;

  constructor(
    private readonly hubUrl = '/.well-known/mercure',
    private readonly factory: EventSourceFactory = (url) => new EventSource(url),
    private readonly backoffMs: (attempt: number) => number = (n) => Math.min(30_000, 500 * 2 ** n),
    private readonly warn: (message: string, cause: unknown) => void = (m, c) => console.warn(m, c),
  ) {
    this.stream = new Observable<MessageEvent<string>>((subscriber) => {
      let source: EventSourceLike | null = null;
      let lastId = '';
      let attempt = 0;
      let timer: ReturnType<typeof setTimeout> | undefined;
      let closed = false;

      this.state.next('connecting');
      const start = (): void => {
        const query = new URLSearchParams(TOPICS.map((topic) => ['match', topic]));
        if (lastId !== '') {
          query.set('lastEventID', lastId);
        }
        const es = this.factory(`${this.hubUrl}?${query}`);
        source = es;
        es.onopen = () => {
          attempt = 0;
          this.state.next('connected');
        };
        es.addEventListener('message', (e) => {
          lastId = e.lastEventId || lastId;
          const rejection = this.rejection(e.data);
          if (rejection === null) {
            subscriber.next(e);
          } else {
            this.warn('Realtime message ignored.', rejection); // an invalid message does not cut the stream
          }
        });
        es.onerror = () => {
          this.state.next('reconnecting');
          if (es.readyState === CLOSED && !closed) {
            es.close();
            timer = setTimeout(start, this.backoffMs(attempt++)); // the browser gave up: resume with Last-Event-ID
          }
        };
      };
      start();

      return () => {
        closed = true;
        clearTimeout(timer);
        source?.close();
        this.state.next('idle');
      };
    }).pipe(share({ resetOnRefCountZero: true, resetOnComplete: true, resetOnError: true }));
  }

  messages = (): Observable<MessageEvent<string>> => this.stream;

  connection = (): Observable<ConnectionState> => this.state.pipe(distinctUntilChanged());

  /** Null for a message of the contract, otherwise the reason to drop it. */
  private rejection(data: string): MalformedMessageError | null {
    let type: unknown;
    try {
      type = (JSON.parse(data) as { type?: unknown } | null)?.type;
    } catch (cause) {
      return new MalformedMessageError({ cause });
    }
    if (typeof type === 'string' && (KNOWN_TYPES.includes(type) || isRequestMessage(data))) {
      return null;
    }
    return new MalformedMessageError();
  }
}
