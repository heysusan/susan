import { firstValueFrom } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./http-conversation-gateway');
beforeEach(async () => {
  M = await import('./http-conversation-gateway');
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const recording = (response: () => Response) => {
  const urls: string[] = [];
  const fetcher = async (url: RequestInfo | URL, init?: RequestInit) => {
    urls.push(`${init?.method ?? 'GET'} ${String(url)}`);
    return response();
  };
  return { urls, fetcher };
};

describe('HttpConversationGateway', () => {
  it('reads the conversation of a run on GET /runs/{id}/conversation, with the identifier encoded', async () => {
    const { urls, fetcher } = recording(() => json({ entries: [] }));

    const entries = await firstValueFrom(new M.HttpConversationGateway('/api', fetcher).conversation('r 1/a'));

    expect(urls).toEqual(['GET /api/runs/r%201%2Fa/conversation']);
    expect(entries).toEqual([]);
  });

  it('maps each entry to the domain, in the order of the response', async () => {
    const { fetcher } = recording(() =>
      json({
        entries: [
          { kind: 'question', request: 'r0/q1', text: 'Pour quel public ?', at: null, options: [] },
          { kind: 'answer', request: 'r0/q1', text: 'Comptables', at: null },
          { kind: 'question', request: 'r1/q2', text: 'Quel format ?', at: '2026-11-26T10:00:00Z', options: ['CSV', 'JSON'] },
          { kind: 'answer', request: 'r1/q2', text: 'CSV', at: '2026-11-26T10:05:00Z' },
        ],
      }),
    );

    const entries = await firstValueFrom(new M.HttpConversationGateway('/api', fetcher).conversation('r2'));

    expect(entries).toMatchObject([
      { kind: 'question', request: 'r0/q1', text: 'Pour quel public ?', at: null, options: [] },
      { kind: 'answer', request: 'r0/q1', text: 'Comptables', at: null, options: [] },
      { kind: 'question', request: 'r1/q2', text: 'Quel format ?', at: new Date('2026-11-26T10:00:00Z'), options: ['CSV', 'JSON'] },
      { kind: 'answer', request: 'r1/q2', text: 'CSV', at: new Date('2026-11-26T10:05:00Z'), options: [] },
    ]);
    for (const entry of entries) {
      expect(typeof entry.sequence).toBe('number');
    }
  });

  it('maps the problem cross_site_request to a rejected read', async () => {
    const { fetcher } = recording(() =>
      json({ type: 'about:blank', title: 'Forbidden', status: 403, code: 'cross_site_request', detail: 'This request comes from another site.' }, 403),
    );

    const read = firstValueFrom(new M.HttpConversationGateway('/api', fetcher).conversation('r1'));

    await expect(read).rejects.toBeInstanceOf(GatewayRejectedError);
    await expect(read).rejects.toMatchObject({ status: 403, code: 'cross_site_request' });
  });

  it('maps a network failure to an unreachable server', async () => {
    const fetcher = async (): Promise<Response> => {
      throw new TypeError('Failed to fetch');
    };

    await expect(firstValueFrom(new M.HttpConversationGateway('/api', fetcher).conversation('r1'))).rejects.toBeInstanceOf(GatewayUnreachableError);
  });
});
