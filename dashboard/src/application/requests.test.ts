import { of, Subject, throwError, type Observable } from 'rxjs';
import { describe, expect, it } from 'vitest';
import type { AgentRequest } from '../domain/agent-request';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import { RequestsBoard, type RequestsGateway } from './requests';

const request = (id: string, over: Partial<AgentRequest> = {}): AgentRequest => ({
  id, itemId: 'a', runId: 'run-1', kind: 'decision', question: 'A ou B ?', options: ['A', 'B'], recommended: 'A', resumeStep: 'check',
  sequence: 1, state: 'open', response: null, deadline: new Date('2026-11-02T10:00:00Z'), overdue: false, ...over,
});

class Fake implements RequestsGateway {
  open: AgentRequest[] = [request('run-1/q1'), request('run-1/q2')];
  listError: Error | null = null;
  answerError: Error | null = null;
  answers: [string, string][] = [];
  resumed: string[] = [];
  resumeError: Error | null = null;
  resume = (id: string): Observable<void> => {
    this.resumed.push(id);
    return this.resumeError ? throwError(() => this.resumeError) : of(undefined);
  };
  listOpen = (): Observable<readonly AgentRequest[]> => (this.listError ? throwError(() => this.listError) : of([...this.open]));
  answer = (id: string, text: string): Observable<AgentRequest> => {
    this.answers.push([id, text]);
    return this.answerError ? throwError(() => this.answerError) : of(request(id, { state: 'answered', response: text }));
  };
}

describe('RequestsBoard', () => {
  it('starts loading, then lists the open requests', async () => {
    const board = new RequestsBoard(new Fake());
    expect(board.current.kind).toBe('loading');
    await board.refresh();
    expect(board.current).toMatchObject({ kind: 'ready', value: [{ id: 'run-1/q1' }, { id: 'run-1/q2' }] });
  });

  it('fails when the first read fails, and keeps the list it has when a later read fails', async () => {
    const gateway = new Fake();
    gateway.listError = new GatewayUnreachableError();
    const board = new RequestsBoard(gateway);
    await board.refresh();
    expect(board.current).toEqual({ kind: 'failed', reason: 'unreachable' });

    gateway.listError = null;
    await board.refresh();
    gateway.listError = new GatewayRejectedError(500, 'internal_error');
    await board.refresh();
    expect(board.current.kind).toBe('ready');
  });

  it('removes a request from the list once its answer is recorded', async () => {
    const gateway = new Fake();
    const board = new RequestsBoard(gateway);
    await board.refresh();

    const outcome = await board.answer('run-1/q1', '  A ');

    expect(outcome.kind).toBe('answered');
    expect(gateway.answers).toEqual([['run-1/q1', 'A']]);
    expect(board.current).toMatchObject({ kind: 'ready', value: [{ id: 'run-1/q2' }] });
  });

  it('does not send an empty answer', async () => {
    const gateway = new Fake();
    const board = new RequestsBoard(gateway);
    await board.refresh();
    expect(await board.answer('run-1/q1', '   ')).toEqual({ kind: 'empty' });
    expect(gateway.answers).toEqual([]);
  });

  it('tells that someone answered first and drops the request: the first answer stands', async () => {
    const gateway = new Fake();
    gateway.answerError = new GatewayRejectedError(409, 'request_already_answered');
    const board = new RequestsBoard(gateway);
    await board.refresh();

    expect(await board.answer('run-1/q1', 'B')).toEqual({ kind: 'already-answered' });
    expect(board.current).toMatchObject({ kind: 'ready', value: [{ id: 'run-1/q2' }] });
  });

  it('keeps the answer when the run did not resume, and says so', async () => {
    const gateway = new Fake();
    gateway.answerError = new GatewayRejectedError(502, 'resume_failed');
    const board = new RequestsBoard(gateway);
    await board.refresh();

    const outcome = await board.answer('run-1/q1', 'A');

    expect(outcome).toMatchObject({ kind: 'answered-not-resumed', request: { id: 'run-1/q1', response: 'A' } });
    expect(board.current).toMatchObject({ kind: 'ready', value: [{ id: 'run-1/q2' }] });
  });

  it('reports a network failure and keeps the request, so the answer can be sent again', async () => {
    const gateway = new Fake();
    gateway.answerError = new GatewayUnreachableError();
    const board = new RequestsBoard(gateway);
    await board.refresh();

    expect(await board.answer('run-1/q1', 'A')).toEqual({ kind: 'failed', reason: 'unreachable' });
    expect(board.current).toMatchObject({ kind: 'ready', value: [{ id: 'run-1/q1' }, { id: 'run-1/q2' }] });
  });

  it('lets a programming error rise', async () => {
    const gateway = new Fake();
    gateway.answerError = new TypeError('bug');
    const board = new RequestsBoard(gateway);
    await board.refresh();
    await expect(board.answer('run-1/q1', 'A')).rejects.toThrow('bug');
  });
});

describe('RequestsBoard.resume', () => {
  it('asks again for the resumption of the run', async () => {
    const gateway = new Fake();
    const board = new RequestsBoard(gateway);
    expect(await board.resume('run-1/q1')).toEqual({ kind: 'resumed' });
    expect(gateway.resumed).toEqual(['run-1/q1']);
  });

  it('reports a failure without throwing', async () => {
    const gateway = new Fake();
    gateway.resumeError = new GatewayRejectedError(502, 'resume_failed');
    expect(await new RequestsBoard(gateway).resume('run-1/q1')).toEqual({ kind: 'failed', refusal: null });
    gateway.resumeError = new GatewayRejectedError(502, 'resume_failed', { title: 'Identifiants manquants', hint: 'Créez le fichier.' });
    expect(await new RequestsBoard(gateway).resume('run-1/q1')).toEqual({ kind: 'failed', refusal: { title: 'Identifiants manquants', hint: 'Créez le fichier.' } });
  });
});

describe('RequestsBoard.follow', () => {
  it('reads the list again after a burst of events, once', async () => {
    const gateway = new Fake();
    let reads = 0;
    const listOpen = gateway.listOpen;
    gateway.listOpen = () => {
      reads++;
      return listOpen();
    };
    const board = new RequestsBoard(gateway);
    const changes = new Subject<void>();
    const subscription = board.follow({ changes: () => changes });

    changes.next();
    changes.next();
    changes.next();
    await new Promise((r) => setTimeout(r, 120));

    expect(reads).toBe(1);
    expect(board.current.kind).toBe('ready');
    subscription.unsubscribe();
  });
});
