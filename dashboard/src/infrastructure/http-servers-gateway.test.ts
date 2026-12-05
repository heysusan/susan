import { firstValueFrom } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { HttpServersGateway } from './http-servers-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const entry = (state: object) => ({
  id: 's1', name: 'park', url: 'http://127.0.0.1:2511', registeredAt: '2026-10-27T09:00:00Z',
  reachability: { checkedAt: '2026-10-27T09:00:05Z', ...state },
});

describe('HttpServersGateway', () => {
  it('maps the three reachability states of the contract to the domain', async () => {
    const gateway = new HttpServersGateway('/api', async () =>
      json({ items: [entry({ state: 'reachable', reason: null }), entry({ state: 'unreachable', reason: 'timeout' }), entry({ state: 'unknown', reason: null })] }),
    );
    const [reachable, unreachable, unknown] = await firstValueFrom(gateway.list());
    expect(reachable?.reachability).toEqual({ state: 'reachable', checkedAt: new Date('2026-10-27T09:00:05Z') });
    expect(unreachable?.reachability).toMatchObject({ state: 'unreachable', reason: 'timeout' });
    expect(unknown?.reachability.state).toBe('unknown');
    expect(reachable).toMatchObject({ id: 's1', name: 'park', url: 'http://127.0.0.1:2511', registeredAt: new Date('2026-10-27T09:00:00Z') });
  });

  it('registers with a JSON body to /servers and maps the answer', async () => {
    const calls: { url: string; init: RequestInit }[] = [];
    const gateway = new HttpServersGateway('/api', async (url, init) => {
      calls.push({ url: String(url), init: init ?? {} });
      return json(entry({ state: 'unknown', reason: null }), 201);
    });
    const created = await firstValueFrom(gateway.register('park', 'http://127.0.0.1:2511'));
    expect(created.name).toBe('park');
    expect(calls[0]?.url).toBe('/api/servers');
    expect(calls[0]?.init.method).toBe('POST');
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({ name: 'park', url: 'http://127.0.0.1:2511' });
    expect(new Headers(calls[0]?.init.headers).get('Content-Type')).toBe('application/json');
  });

  it('removes with a DELETE on the encoded identifier, and expects no body', async () => {
    const calls: { url: string; method: string | undefined }[] = [];
    const gateway = new HttpServersGateway('/api', async (url, init) => {
      calls.push({ url: String(url), method: init?.method });
      return new Response(null, { status: 204 });
    });
    await expect(firstValueFrom(gateway.remove('a/b'), { defaultValue: undefined })).resolves.toBeUndefined();
    expect(calls).toEqual([{ url: '/api/servers/a%2Fb', method: 'DELETE' }]);
  });

  it('keeps the stable code of a problem, and null when there is none', async () => {
    const taken = new HttpServersGateway('/api', async () => json({ code: 'server_name_taken' }, 409));
    await expect(firstValueFrom(taken.register('x', 'http://x'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 409, code: 'server_name_taken' });
    const html = new HttpServersGateway('/api', async () => new Response('<html>', { status: 502 }));
    await expect(firstValueFrom(html.list())).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 502, code: null });
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new TypeError('network');
    const gateway = new HttpServersGateway('/api', async () => { throw cause; });
    await expect(firstValueFrom(gateway.list())).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
