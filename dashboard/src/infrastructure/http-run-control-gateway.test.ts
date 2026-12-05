import { lastValueFrom, toArray } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./http-run-control-gateway');
beforeEach(async () => {
  M = await import('./http-run-control-gateway');
});

/** Stands for the error that fetch throws when the network fails. */
class NetworkFailure extends Error {}

type Call = { url: string; init: RequestInit };
const recording = (answer: () => Response) => {
  const calls: Call[] = [];
  const gateway = new M.HttpRunControlGateway('/api', async (url, init) => {
    calls.push({ url: String(url), init: init ?? {} });
    return answer();
  });
  return { calls, gateway };
};

describe('HttpRunControlGateway', () => {
  it('cancels a run with a POST on the cancellation of the encoded identifier and completes on 202 (Run cancelled)', async () => {
    const { calls, gateway } = recording(() => new Response(null, { status: 202 }));
    await expect(lastValueFrom(gateway.cancel('a/b').pipe(toArray()))).resolves.toBeDefined();
    expect(calls).toHaveLength(1);
    expect(calls[0]?.url).toBe('/api/runs/a%2Fb/cancellation');
    expect(calls[0]?.init.method).toBe('POST');
  });

  it('turns a 409 run_finished Problem into a rejection carrying that code (Run already ended)', async () => {
    const problem = { type: 'about:blank', title: 'Run finished', status: 409, code: 'run_finished' };
    const { gateway } = recording(() => new Response(JSON.stringify(problem), { status: 409, headers: { 'Content-Type': 'application/problem+json' } }));
    await expect(lastValueFrom(gateway.cancel('r42'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 409, code: 'run_finished' });
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new NetworkFailure('network');
    const gateway = new M.HttpRunControlGateway('/api', async () => {
      throw cause;
    });
    await expect(lastValueFrom(gateway.cancel('r42'))).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
