import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { RunControlGateway } from './run-control';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./run-control');
beforeEach(async () => {
  M = await import('./run-control');
});

/** A defect of the code, which no outcome describes. */
class DefectError extends Error {}

class InMemoryRunControlGateway implements RunControlGateway {
  readonly cancelled: string[] = [];
  constructor(private readonly error: unknown = null) {}

  cancel = (id: string): Observable<void> => {
    this.cancelled.push(id);
    return this.error === null ? of(undefined) : throwError(() => this.error);
  };
}

describe('cancelRun', () => {
  it('asks the gateway to cancel the run and reports the cancellation as requested (Run cancelled)', async () => {
    const gateway = new InMemoryRunControlGateway();
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'requested' });
    expect(gateway.cancelled).toEqual(['r42']);
  });

  it('reports a run that ended before the cancellation (Run already ended)', async () => {
    const gateway = new InMemoryRunControlGateway(new GatewayRejectedError(409, 'run_finished'));
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'failed', reason: 'run-finished' });
  });

  it('reports a run that the operator no longer lists (Run unknown to the operator)', async () => {
    const gateway = new InMemoryRunControlGateway(new GatewayRejectedError(404, 'run_not_found'));
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'failed', reason: 'run-not-found' });
  });

  it('reports an unreachable operator on a 502 operator_unreachable (Operator unreachable)', async () => {
    const gateway = new InMemoryRunControlGateway(new GatewayRejectedError(502, 'operator_unreachable'));
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'failed', reason: 'unreachable' });
  });

  it('reports an unreachable server when the dashboard does not answer', async () => {
    const gateway = new InMemoryRunControlGateway(new GatewayUnreachableError());
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'failed', reason: 'unreachable' });
  });

  it('reports a cross-site request', async () => {
    const gateway = new InMemoryRunControlGateway(new GatewayRejectedError(403, 'cross_site_request'));
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'failed', reason: 'cross-site' });
  });

  it('reports any other refusal as rejected', async () => {
    const gateway = new InMemoryRunControlGateway(new GatewayRejectedError(403, 'sign_in_required'));
    await expect(M.cancelRun(gateway, 'r42')).resolves.toEqual({ kind: 'failed', reason: 'rejected' });
  });

  it('rethrows an error that no outcome describes', async () => {
    const defect = new DefectError('defect');
    const gateway = new InMemoryRunControlGateway(defect);
    await expect(M.cancelRun(gateway, 'r42')).rejects.toBe(defect);
  });
});
