import { firstValueFrom } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayUnreachableError } from '../application/errors';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./http-board-gateway');
const MODULE = './http-board-gateway';
beforeEach(async () => {
  M = (await import(/* @vite-ignore */ MODULE)) as typeof import('./http-board-gateway');
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const recording = (answer: () => Response) => {
  const calls: string[] = [];
  const gateway = new M.HttpEstimateGateway('/api', async (url) => {
    calls.push(String(url));
    return answer();
  });
  return { calls, gateway };
};

describe('HttpEstimateGateway', () => {
  it('reads the estimate with a GET on /estimates whose workflow encodes the slash', async () => {
    const { calls, gateway } = recording(() => json({ runs: 3, median: { totalMicros: 500000, tokens: 182000 } }));
    const estimate = await firstValueFrom(gateway.estimate('susan', 'openspec-tdd/flow-apply'));
    expect(calls).toEqual(['/api/estimates?project=susan&workflow=openspec-tdd%2Fflow-apply']);
    expect(estimate).toEqual({ runs: 3, median: { totalMicros: 500000, tokens: 182000 } });
  });

  it('reads an estimate without history as is (No history)', async () => {
    const { gateway } = recording(() => json({ runs: 0, median: null }));
    expect(await firstValueFrom(gateway.estimate('susan', 'openspec-tdd/flow-apply'))).toEqual({ runs: 0, median: null });
  });

  it('maps a network failure to an unreachable error with its cause (Estimate unavailable)', async () => {
    const cause = new TypeError('network');
    const gateway = new M.HttpEstimateGateway('/api', async () => {
      throw cause;
    });
    await expect(firstValueFrom(gateway.estimate('susan', 'openspec-tdd/flow-apply'))).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
