import { of, Subject, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import type { AgentRequest } from '../domain/agent-request';
import type { ConversationEntry } from '../domain/conversation';
import { GatewayRejectedError } from './errors';
import { RequestsBoard, type RequestsGateway } from './requests';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./conversation');
beforeEach(async () => {
  M = await import('./conversation');
});

const question: ConversationEntry = {
  kind: 'question', request: 'r1/q1', sequence: 1, text: 'Quel format ?', at: new Date('2026-11-26T10:00:00Z'), options: ['CSV', 'JSON'],
};
const answer: ConversationEntry = {
  kind: 'answer', request: 'r1/q1', sequence: 1, text: 'CSV', at: new Date('2026-11-26T10:05:00Z'), options: [],
};

class FakeConversations {
  entries: ConversationEntry[] = [question];
  error: Error | null = null;
  reads: string[] = [];
  conversation = (runId: string): Observable<readonly ConversationEntry[]> => {
    this.reads.push(runId);
    return this.error ? throwError(() => this.error) : of([...this.entries]);
  };
}

const request = (id: string, over: Partial<AgentRequest> = {}): AgentRequest => ({
  id, itemId: 'item-1', runId: 'r1', kind: 'decision', question: 'Quel format ?', options: ['CSV', 'JSON'], recommended: null,
  resumeStep: 'check', sequence: 1, state: 'open', response: null, deadline: new Date('2026-11-27T10:00:00Z'), overdue: false, ...over,
});

/** The requests side: the first answer to a request stands, a later one is refused with `request_already_answered`. */
class FakeRequests implements RequestsGateway {
  recorded = new Map<string, string>();
  answerError: Error | null = null;
  sent: [string, string][] = [];
  listOpen = (): Observable<readonly AgentRequest[]> => of([request('r1/q1')]);
  resume = (): Observable<void> => of(undefined);
  answer = (id: string, text: string): Observable<AgentRequest> => {
    this.sent.push([id, text]);
    if (this.answerError) return throwError(() => this.answerError);
    if (this.recorded.has(id)) return throwError(() => new GatewayRejectedError(409, 'request_already_answered'));
    this.recorded.set(id, text);
    return of(request(id, { state: 'answered', response: text }));
  };
}

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

describe('FollowConversation', () => {
  it('starts loading, then holds the conversation of its run', async () => {
    const conversations = new FakeConversations();
    const follow = new M.FollowConversation('r2', conversations, new RequestsBoard(new FakeRequests()));
    expect(follow.current.kind).toBe('loading');

    await follow.refresh();

    expect(conversations.reads).toEqual(['r2']);
    expect(follow.current).toEqual({ kind: 'ready', value: [question] });
  });

  it('reads the conversation again on a change of the requests feed', async () => {
    const conversations = new FakeConversations();
    const follow = new M.FollowConversation('r1', conversations, new RequestsBoard(new FakeRequests()));
    await follow.refresh();
    const changes = new Subject<void>();
    const subscription = follow.follow({ changes: () => changes });

    conversations.entries = [question, answer];
    changes.next();
    await wait(120);

    expect(follow.current).toEqual({ kind: 'ready', value: [question, answer] });
    subscription.unsubscribe();
  });

  it('reads the conversation once per burst of changes within 50 ms', async () => {
    const conversations = new FakeConversations();
    const follow = new M.FollowConversation('r1', conversations, new RequestsBoard(new FakeRequests()));
    const changes = new Subject<void>();
    const subscription = follow.follow({ changes: () => changes });

    changes.next();
    changes.next();
    changes.next();
    await wait(120);
    expect(conversations.reads).toEqual(['r1']);

    changes.next();
    await wait(120);
    expect(conversations.reads).toEqual(['r1', 'r1']);
    subscription.unsubscribe();
  });

  it('reports a read refused as cross-site as a failed conversation', async () => {
    const conversations = new FakeConversations();
    conversations.error = new GatewayRejectedError(403, 'cross_site_request');
    const follow = new M.FollowConversation('r1', conversations, new RequestsBoard(new FakeRequests()));

    await follow.refresh();

    expect(follow.current).toEqual({ kind: 'failed', reason: 'rejected' });
  });

  it('sends the answer through RequestsBoard.answer and returns answered', async () => {
    const requests = new FakeRequests();
    const follow = new M.FollowConversation('r1', new FakeConversations(), new RequestsBoard(requests));

    const outcome = await follow.answer('r1/q1', ' CSV ');

    expect(requests.sent).toEqual([['r1/q1', 'CSV']]);
    expect(outcome).toMatchObject({ kind: 'answered', request: { id: 'r1/q1', response: 'CSV' } });
  });

  it('returns already-answered when the request has an answer already', async () => {
    const requests = new FakeRequests();
    requests.recorded.set('r1/q1', 'JSON');
    const follow = new M.FollowConversation('r1', new FakeConversations(), new RequestsBoard(requests));

    expect(await follow.answer('r1/q1', 'CSV')).toEqual({ kind: 'already-answered' });
    expect(requests.recorded.get('r1/q1')).toBe('JSON');
  });

  it('returns answered-not-resumed with the refusal when the run did not resume', async () => {
    const requests = new FakeRequests();
    const refusal = { title: 'Identifiants manquants', hint: 'Créez le fichier.' };
    requests.answerError = new GatewayRejectedError(502, 'resume_failed', refusal);
    const follow = new M.FollowConversation('r1', new FakeConversations(), new RequestsBoard(requests));

    expect(await follow.answer('r1/q1', 'CSV')).toMatchObject({ kind: 'answered-not-resumed', request: { id: 'r1/q1', response: 'CSV' }, refusal });
  });

  it('Answer from both views: the first answer stands and the second is refused with its cause', async () => {
    const requests = new FakeRequests();
    const board = new RequestsBoard(requests);
    await board.refresh();
    const follow = new M.FollowConversation('r1', new FakeConversations(), board);

    expect((await follow.answer('r1/q1', 'CSV')).kind).toBe('answered');
    expect(await board.answer('r1/q1', 'JSON')).toEqual({ kind: 'already-answered' });

    expect(requests.recorded.get('r1/q1')).toBe('CSV');
    expect(requests.sent).toEqual([['r1/q1', 'CSV'], ['r1/q1', 'JSON']]);
  });
});
