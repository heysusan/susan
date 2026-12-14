import { BehaviorSubject, debounceTime, firstValueFrom, type Observable, type Subscription } from 'rxjs';
import type { ConversationEntry } from '../domain/conversation';
import { type AnswerOutcome, failure, REFRESH_DEBOUNCE_MS, type RequestsBoard, type RequestsFeed } from './requests';
import type { View } from './usecases';

/** Reads the conversation of a run. The stream emits once then completes, or throws an error of `errors.ts`. */
export interface ConversationGateway {
  conversation(runId: string): Observable<readonly ConversationEntry[]>;
}

/** Holds the conversation of one run, reads it again on each change of the requests, and answers through the requests board. */
export class FollowConversation {
  private readonly subject = new BehaviorSubject<View<readonly ConversationEntry[]>>({ kind: 'loading' });

  constructor(
    private readonly runId: string,
    private readonly gateway: ConversationGateway,
    private readonly board: RequestsBoard,
  ) {}

  state$(): Observable<View<readonly ConversationEntry[]>> {
    return this.subject.asObservable();
  }

  get current(): View<readonly ConversationEntry[]> {
    return this.subject.value;
  }

  follow(feed: RequestsFeed): Subscription {
    return feed
      .changes()
      .pipe(debounceTime(REFRESH_DEBOUNCE_MS))
      .subscribe(() => void this.refresh());
  }

  /** Reads the conversation again. A conversation already shown stays in place if the read fails. */
  async refresh(): Promise<void> {
    try {
      this.subject.next({ kind: 'ready', value: await firstValueFrom(this.gateway.conversation(this.runId)) });
    } catch (error) {
      const reason = failure(error);
      if (this.current.kind !== 'ready') {
        this.subject.next({ kind: 'failed', reason });
      }
    }
  }

  /** The same path as the requests view: the first answer to a request stands, whichever view sent it. */
  answer(id: string, text: string): Promise<AnswerOutcome> {
    return this.board.answer(id, text);
  }
}
