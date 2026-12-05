import { firstValueFrom } from 'rxjs';
import { describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { HttpRepositoriesGateway } from './http-repositories-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const repo = (fullName: string, project: string | null = null) => {
  const [owner, name] = fullName.split('/');
  return { fullName, owner, name, private: true, archived: false, mirror: false, empty: false, defaultBranch: 'main', project };
};

describe('HttpRepositoriesGateway', () => {
  it('reads every page of GET /repositories until it holds the total', async () => {
    const calls: string[] = [];
    const pages: Record<string, unknown> = {
      '1': { repositories: [repo('acme/api'), repo('heysusan/susan-dev', 'susan')], total: 3, page: 1, limit: 2, state: 'fresh', refreshedAt: null },
      '2': { repositories: [repo('zed/x')], total: 3, page: 2, limit: 2, state: 'fresh', refreshedAt: null },
    };
    const gateway = new HttpRepositoriesGateway('/api', async (url) => {
      calls.push(String(url));
      return json(pages[new URL(String(url), 'http://x').searchParams.get('page') ?? '']);
    }, 2);
    const all = await firstValueFrom(gateway.all());
    expect(calls).toEqual(['/api/repositories?limit=2&page=1', '/api/repositories?limit=2&page=2']);
    expect(all.map((r) => r.fullName)).toEqual(['acme/api', 'heysusan/susan-dev', 'zed/x']);
    expect(all[1]).toEqual({ fullName: 'heysusan/susan-dev', owner: 'heysusan', name: 'susan-dev', private: true, archived: false, mirror: false, empty: false, project: 'susan' });
  });

  it('stops on an empty page even when the total is larger', async () => {
    let reads = 0;
    const gateway = new HttpRepositoriesGateway('/api', async () => {
      reads++;
      return json({ repositories: [], total: 9, page: 1, limit: 500, state: 'stale', refreshedAt: null });
    });
    expect(await firstValueFrom(gateway.all())).toEqual([]);
    expect(reads).toBe(1);
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new TypeError('network');
    const gateway = new HttpRepositoriesGateway('/api', async () => {
      throw cause;
    });
    await expect(firstValueFrom(gateway.all())).rejects.toSatisfy((e: unknown) => e instanceof GatewayUnreachableError && e.cause === cause);
  });

  it('maps an error status to a rejected error', async () => {
    const gateway = new HttpRepositoriesGateway('/api', async () => json({}, 500));
    await expect(firstValueFrom(gateway.all())).rejects.toSatisfy((e: unknown) => e instanceof GatewayRejectedError && e.status === 500);
  });

  it('reads the repositories of one owner with GET /repositories?owner=, page after page, with the state of the list', async () => {
    const calls: string[] = [];
    const gateway = new HttpRepositoriesGateway('/api', async (url) => {
      calls.push(String(url));
      const page = new URL(String(url), 'http://x').searchParams.get('page');
      return json(
        page === '1'
          ? { repositories: [repo('acme/api')], total: 2, page: 1, limit: 1, state: 'stale', refreshedAt: null }
          : { repositories: [repo('acme/web')], total: 2, page: 2, limit: 1, state: 'stale', refreshedAt: null },
      );
    }, 1);
    const owned = await firstValueFrom(gateway.ofOwner('a&b'));
    expect(calls).toEqual(['/api/repositories?owner=a%26b&limit=1&page=1', '/api/repositories?owner=a%26b&limit=1&page=2']);
    expect(owned.repositories.map((r) => r.fullName)).toEqual(['acme/api', 'acme/web']);
    expect(owned.state).toBe('stale');
  });
});
