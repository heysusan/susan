import { firstValueFrom } from 'rxjs';
import { describe, expect, it } from 'vitest';
import { GatewayRejectedError } from '../application/errors';
import { HttpClientsGateway } from './http-clients-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

describe('HttpClientsGateway', () => {
  it('reads a page of the clients with its query and maps the dates', async () => {
    const calls: string[] = [];
    const gateway = new HttpClientsGateway('/api', async (url) => {
      calls.push(String(url));
      return json({
        clients: [
          {
            name: 'acme', kind: 'organization', favorite: true, repositories: 3, openCards: 4, awaitingYou: 2, failedRuns24h: 1,
            nextMilestone: { repository: 'acme/site', id: 1, title: 'Lancement', dueOn: '2026-12-15T00:00:00Z', late: false },
            lastActivity: '2026-11-30T08:00:00Z',
          },
          { name: 'zed', kind: null, favorite: false, repositories: 0, openCards: 1, awaitingYou: 0, failedRuns24h: 0, nextMilestone: null, lastActivity: null },
        ],
        total: 12, page: 2, limit: 10,
      });
    });
    const page = await firstValueFrom(gateway.list({ q: 'ac me', show: 'favorites', page: 2 }));
    expect(calls).toEqual(['/api/clients?show=favorites&page=2&q=ac+me']);
    expect(page.total).toBe(12);
    expect(page.clients[0]!.nextMilestone!.dueOn).toEqual(new Date('2026-12-15T00:00:00Z'));
    expect(page.clients[0]!.lastActivity).toEqual(new Date('2026-11-30T08:00:00Z'));
    expect(page.clients[1]).toMatchObject({ kind: null, nextMilestone: null, lastActivity: null });
  });

  it('leaves out an empty query', async () => {
    const calls: string[] = [];
    const gateway = new HttpClientsGateway('/api', async (url) => {
      calls.push(String(url));
      return json({ clients: [], total: 0, page: 1, limit: 10 });
    });
    await firstValueFrom(gateway.list({ q: '', show: 'active', page: 1 }));
    expect(calls).toEqual(['/api/clients?show=active&page=1']);
  });

  it('passes the size of the page when the query names one', async () => {
    const calls: string[] = [];
    const gateway = new HttpClientsGateway('/api', async (url) => {
      calls.push(String(url));
      return json({ clients: [], total: 0, page: 1, limit: 100 });
    });
    await firstValueFrom(gateway.list({ q: '', show: 'all', page: 3, limit: 100 }));
    expect(calls).toEqual(['/api/clients?show=all&page=3&limit=100']);
  });

  it('marks and unmarks a favorite', async () => {
    const calls: [string, string | undefined][] = [];
    const gateway = new HttpClientsGateway('/api', async (url, init) => {
      calls.push([String(url), init?.method]);
      return new Response(null, { status: 204 });
    });
    await firstValueFrom(gateway.favorite('acme corp'));
    await firstValueFrom(gateway.unfavorite('acme'));
    expect(calls).toEqual([
      ['/api/clients/acme%20corp/favorite', 'PUT'],
      ['/api/clients/acme/favorite', 'DELETE'],
    ]);
  });

  it('maps a refusal to a rejected error', async () => {
    const gateway = new HttpClientsGateway('/api', async () => json({ code: 'cross_site_request' }, 403));
    await expect(firstValueFrom(gateway.favorite('acme'))).rejects.toSatisfy(
      (e: unknown) => e instanceof GatewayRejectedError && e.status === 403 && e.code === 'cross_site_request',
    );
  });
});
