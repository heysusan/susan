import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { RealtimeConnection } from '../application/ports';
import { MercureConnection } from './mercure-connection';
import type { EventSourceLike } from './mercure-feed';

class FakeEventSource implements EventSourceLike {
  static all: FakeEventSource[] = [];
  readyState = 0;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  private listener: ((e: MessageEvent<string>) => void) | null = null;
  closed = false;
  constructor(readonly url: string) { FakeEventSource.all.push(this); }
  addEventListener(_: 'message', l: (e: MessageEvent<string>) => void) { this.listener = l; }
  close() { this.closed = true; this.readyState = 2; }
  emit(data: string, id = '') { this.listener?.({ data, lastEventId: id } as MessageEvent<string>); }
}

const factory = vi.fn((url: string) => new FakeEventSource(url));
const connect = (warn = vi.fn()) => new MercureConnection('/hub', factory, (n) => 10 * (n + 1), warn);

const runFinished = JSON.stringify({ type: 'run.finished', runId: 'r1', status: 'succeeded', at: '2026-10-13T09:05:00Z' });
const requestOpened = JSON.stringify({ type: 'request.opened', requestId: 'q', itemId: 'a', runId: 'r1', kind: 'decision', question: '?', deadline: '2026-11-02T10:00:00Z', at: '2026-11-02T09:00:00Z' });
const itemChanged = JSON.stringify({ type: 'item.status_changed', itemId: 'a', status: 'done', at: '2026-11-02T09:10:00Z' });

describe('MercureConnection', () => {
  beforeEach(() => { FakeEventSource.all = []; factory.mockClear(); vi.useFakeTimers(); });
  afterEach(() => vi.useRealTimers());

  it('implements the RealtimeConnection port', () => {
    const port: RealtimeConnection = connect();
    expect(typeof port.messages).toBe('function');
    expect(typeof port.connection).toBe('function');
  });

  it('opens one connection to the /runs, /requests and /items topics, shared, and closes it with the last subscriber', () => {
    const c = connect();
    const a = c.messages().subscribe();
    const b = c.messages().subscribe();
    expect(factory).toHaveBeenCalledOnce();
    expect(FakeEventSource.all[0]?.url).toBe('/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems');
    a.unsubscribe();
    expect(FakeEventSource.all[0]?.closed).toBe(false);
    b.unsubscribe();
    expect(FakeEventSource.all[0]?.closed).toBe(true);
  });

  it('subscribes to the /items topic', () => {
    connect().messages().subscribe();
    const topics = new URL(FakeEventSource.all[0]!.url, 'http://localhost').searchParams.getAll('match');
    expect(topics).toContain('/items');
  });

  it('delivers a request message then a run message without warning', () => {
    const warn = vi.fn();
    const seen: string[] = [];
    connect(warn).messages().subscribe((m) => seen.push(m.data));
    FakeEventSource.all[0]?.emit(requestOpened);
    FakeEventSource.all[0]?.emit(runFinished);
    expect(seen).toEqual([requestOpened, runFinished]);
    expect(warn).not.toHaveBeenCalled();
  });

  it('delivers an item.status_changed message without warning', () => {
    const warn = vi.fn();
    const seen: string[] = [];
    connect(warn).messages().subscribe((m) => seen.push(m.data));
    FakeEventSource.all[0]?.emit(itemChanged);
    expect(seen).toEqual([itemChanged]);
    expect(warn).not.toHaveBeenCalled();
  });

  it('drops a message of unknown type with a single warning and keeps the stream', () => {
    const warn = vi.fn();
    const seen: string[] = [];
    connect(warn).messages().subscribe((m) => seen.push(m.data));
    FakeEventSource.all[0]?.emit(JSON.stringify({ type: 'something.else', at: '2026-11-02T09:00:00Z' }));
    FakeEventSource.all[0]?.emit(runFinished);
    expect(seen).toEqual([runFinished]);
    expect(warn).toHaveBeenCalledOnce();
    expect(warn).toHaveBeenCalledWith('Realtime message ignored.', expect.anything());
  });

  it('drops an unreadable message with a single warning and keeps the stream', () => {
    const warn = vi.fn();
    const seen: string[] = [];
    connect(warn).messages().subscribe((m) => seen.push(m.data));
    FakeEventSource.all[0]?.emit('garbage');
    FakeEventSource.all[0]?.emit(requestOpened);
    expect(seen).toEqual([requestOpened]);
    expect(warn).toHaveBeenCalledOnce();
    expect(warn).toHaveBeenCalledWith('Realtime message ignored.', expect.anything());
  });

  it('tracks the connection state and goes back to idle', () => {
    const c = connect();
    const states: string[] = [];
    c.connection().subscribe((s) => states.push(s));
    const sub = c.messages().subscribe();
    FakeEventSource.all[0]?.onopen?.(new Event('open'));
    FakeEventSource.all[0]?.onerror?.(new Event('error'));
    sub.unsubscribe();
    expect(states).toEqual(['idle', 'connecting', 'connected', 'reconnecting', 'idle']);
  });

  it('reconnects with backoff and Last-Event-ID when the browser gives up', () => {
    const sub = connect().messages().subscribe();
    const first = FakeEventSource.all[0]!;
    first.emit(runFinished, 'urn:uuid:42');
    first.readyState = 2;
    first.onerror?.(new Event('error'));
    expect(FakeEventSource.all).toHaveLength(1);
    vi.advanceTimersByTime(10);
    expect(FakeEventSource.all[1]?.url).toBe('/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems&lastEventID=urn%3Auuid%3A42');
    sub.unsubscribe();
    expect(FakeEventSource.all[1]?.closed).toBe(true);
  });

  it('does not reconnect after unsubscribe', () => {
    const sub = connect().messages().subscribe();
    const first = FakeEventSource.all[0]!;
    first.readyState = 2;
    first.onerror?.(new Event('error'));
    sub.unsubscribe();
    vi.advanceTimersByTime(1000);
    expect(FakeEventSource.all).toHaveLength(1);
  });
});
