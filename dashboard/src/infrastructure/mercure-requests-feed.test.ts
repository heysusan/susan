import { describe, expect, it, vi } from 'vitest';
import { MercureConnection } from './mercure-connection';
import { isRequestMessage, MalformedRequestMessageError, MercureRequestsFeed } from './mercure-requests-feed';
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

const open = JSON.stringify({ type: 'request.opened', requestId: 'r', itemId: 'a', runId: 'run', kind: 'decision', question: '?', deadline: '2026-11-02T10:00:00Z', at: '2026-11-02T09:00:00Z' });

describe('isRequestMessage', () => {
  it('accepts the three request messages and ignores the others of the hub', () => {
    for (const type of ['request.opened', 'request.answered', 'request.overdue']) {
      expect(isRequestMessage(JSON.stringify({ type }))).toBe(true);
    }
    expect(isRequestMessage(JSON.stringify({ type: 'item.status_changed' }))).toBe(false);
  });

  it('refuses a message that is not JSON or has no type', () => {
    expect(() => isRequestMessage('nope')).toThrow(MalformedRequestMessageError);
    expect(() => isRequestMessage('{}')).toThrow(MalformedRequestMessageError);
  });
});

describe('MercureRequestsFeed', () => {
  const shared = (sources: FakeSource[]) => {
    const connectionWarn = vi.fn();
    const feedWarn = vi.fn();
    const connection = new MercureConnection('/hub', maker(sources), () => 0, connectionWarn);
    return { connectionWarn, feedWarn, feed: new MercureRequestsFeed(connection, feedWarn) };
  };

  it('subscribes to the shared /runs and /requests connection and signals each request message', () => {
    const sources: FakeSource[] = [];
    const { feed } = shared(sources);
    let signals = 0;
    const subscription = feed.changes().subscribe(() => signals++);

    expect(sources).toHaveLength(1);
    expect(sources[0]!.url).toBe('/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems');
    sources[0]!.emit(open);
    sources[0]!.emit(JSON.stringify({ type: 'item.status_changed' }));
    expect(signals).toBe(1);

    subscription.unsubscribe();
    expect(sources[0]!.closed).toBe(true);
  });

  it('receives only the request message when a run message follows, without warning', () => {
    const sources: FakeSource[] = [];
    const { connectionWarn, feedWarn, feed } = shared(sources);
    let signals = 0;
    feed.changes().subscribe(() => signals++);

    sources[0]!.emit(open);
    sources[0]!.emit(JSON.stringify({ type: 'run.finished', runId: 'run', status: 'success', at: '2026-11-02T09:05:00Z' }));

    expect(signals).toBe(1);
    expect(connectionWarn).not.toHaveBeenCalled();
    expect(feedWarn).not.toHaveBeenCalled();
  });

  it('warns about a malformed message and keeps the stream', () => {
    const sources: FakeSource[] = [];
    const { connectionWarn, feedWarn, feed } = shared(sources);
    let signals = 0;
    feed.changes().subscribe(() => signals++);

    sources[0]!.emit('garbage');
    sources[0]!.emit(open);

    expect(connectionWarn).toHaveBeenCalledOnce();
    expect(connectionWarn).toHaveBeenCalledWith('Realtime message ignored.', expect.anything());
    expect(feedWarn).not.toHaveBeenCalled();
    expect(signals).toBe(1);
  });
});
