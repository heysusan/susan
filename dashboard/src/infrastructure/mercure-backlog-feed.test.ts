import { describe, expect, it, vi } from 'vitest';
import type { BacklogEvent } from '../application/backlog';
import { MercureConnection } from './mercure-connection';
import { backlogEventOf, MalformedBacklogMessageError, MercureBacklogFeed } from './mercure-backlog-feed';
import type { EventSourceLike } from './mercure-feed';

class FakeSource implements EventSourceLike {
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  closed = false;
  private listener: ((e: MessageEvent<string>) => void) | null = null;
  constructor(readonly url: string) {}
  addEventListener(_type: 'message', listener: (e: MessageEvent<string>) => void): void {
    this.listener = listener;
  }
  close(): void {
    this.closed = true;
  }
  emit(data: string, lastEventId = ''): void {
    this.listener?.({ data, lastEventId } as MessageEvent<string>);
  }
}

const maker = (sources: FakeSource[]) => (url: string): FakeSource => {
  const source = new FakeSource(url);
  sources.push(source);
  return source;
};

const statusChanged = JSON.stringify({ type: 'item.status_changed', itemId: 'a', status: 'ready', at: '2026-11-02T09:00:00Z' });
const runFinished = JSON.stringify({ type: 'run.finished', runId: 'run-1', status: 'success', at: '2026-11-02T09:05:00Z' });

describe('backlogEventOf', () => {
  it('reads an item.status_changed message as an item event', () => {
    expect(backlogEventOf(statusChanged)).toEqual({ type: 'item' });
  });

  it('reads a run.finished message as a run event with its run id', () => {
    expect(backlogEventOf(runFinished)).toEqual({ type: 'run', runId: 'run-1' });
  });

  it('reads a run.started message as a run event, and a step.changed message as a step event', () => {
    expect(backlogEventOf(JSON.stringify({ type: 'run.started', runId: 'run-2', workflow: 'w', at: '2026-12-01T09:00:00Z' }))).toEqual({ type: 'run', runId: 'run-2' });
    expect(backlogEventOf(JSON.stringify({ type: 'step.changed', runId: 'run-2', step: 'test', status: 'running', at: '2026-12-01T09:00:00Z' }))).toEqual({
      type: 'step', runId: 'run-2', step: 'test', status: 'running',
    });
  });

  it('refuses a step.changed message without a step name or with an unknown status', () => {
    expect(() => backlogEventOf(JSON.stringify({ type: 'step.changed', runId: 'run-2', status: 'running' }))).toThrow(MalformedBacklogMessageError);
    expect(() => backlogEventOf(JSON.stringify({ type: 'step.changed', runId: 'run-2', step: 'test', status: 'done' }))).toThrow(MalformedBacklogMessageError);
  });

  it('ignores a message of another type of the hub', () => {
    expect(backlogEventOf(JSON.stringify({ type: 'request.opened', requestId: 'r' }))).toBeNull();
  });

  it('refuses a body that is not JSON and chains the parse error', () => {
    let caught: unknown;
    try {
      backlogEventOf('nope');
    } catch (error) {
      caught = error;
    }
    expect(caught).toBeInstanceOf(MalformedBacklogMessageError);
    expect((caught as MalformedBacklogMessageError).cause).toBeInstanceOf(SyntaxError);
  });

  it('refuses a run.finished message without a run id', () => {
    expect(() => backlogEventOf(JSON.stringify({ type: 'run.finished', status: 'success' }))).toThrow(MalformedBacklogMessageError);
  });
});

describe('MercureBacklogFeed', () => {
  it('skips a malformed message with a warning and keeps emitting the next events', () => {
    const sources: FakeSource[] = [];
    const feedWarn = vi.fn();
    const connection = new MercureConnection('/hub', maker(sources), () => 0, vi.fn());
    const feed = new MercureBacklogFeed(connection, feedWarn);
    const events: BacklogEvent[] = [];
    feed.changes().subscribe((event) => events.push(event));

    sources[0]!.emit(JSON.stringify({ type: 'run.finished', status: 'success' }));
    sources[0]!.emit(statusChanged);
    sources[0]!.emit(runFinished);

    expect(feedWarn).toHaveBeenCalledOnce();
    expect(feedWarn).toHaveBeenCalledWith('Realtime message ignored.', expect.any(MalformedBacklogMessageError));
    expect(events).toEqual([{ type: 'item' }, { type: 'run', runId: 'run-1' }]);
  });
});
