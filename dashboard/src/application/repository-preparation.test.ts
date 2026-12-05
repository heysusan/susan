import { of, throwError, type Observable } from 'rxjs';
import { describe, expect, it } from 'vitest';
import type { Readiness } from '../domain/readiness';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import { RepositoryPreparation, type Committed, type ConfirmedFile, type PreparationGateway } from './repository-preparation';

const readiness: Readiness = {
  repository: 'acme/shop', branch: 'trunk', ready: false,
  checks: [{ id: 'gitignore', ok: false, detail: 'x', manual: false }],
  proposal: [{ path: '.gitignore', action: 'update', summary: 'y' }],
};

class FakeGateway implements PreparationGateway {
  reads = 0;
  prepared: [string, readonly ConfirmedFile[]][] = [];
  prepareError: Error | null = null;
  readiness = (): Observable<Readiness> => {
    this.reads++;
    return of(readiness);
  };
  prepare = (repository: string, files: readonly ConfirmedFile[]): Observable<Committed> => {
    this.prepared.push([repository, files]);
    return this.prepareError === null ? of({ branch: 'trunk', commit: 'c0ffee' }) : throwError(() => this.prepareError);
  };
}

describe('RepositoryPreparation', () => {
  it('reads the readiness of a repository once for every card and lane that shows it', async () => {
    const gateway = new FakeGateway();
    const p = new RepositoryPreparation(gateway);
    const [a, b] = await Promise.all([p.readiness('acme/shop'), p.readiness('acme/shop')]);
    expect(a).toEqual({ kind: 'ready', value: readiness });
    expect(b).toBe(a);
    expect(gateway.reads).toBe(1);
    await p.readiness('acme/shop', true);
    expect(gateway.reads).toBe(2);
  });

  it('commits the files of the proposal the person saw, then reads the readiness again', async () => {
    const gateway = new FakeGateway();
    const p = new RepositoryPreparation(gateway);
    await p.readiness('acme/shop');
    expect(await p.prepare(readiness)).toEqual({ kind: 'committed', value: { branch: 'trunk', commit: 'c0ffee' } });
    expect(gateway.prepared).toEqual([['acme/shop', [{ path: '.gitignore', action: 'update' }]]]);
    await p.readiness('acme/shop');
    expect(gateway.reads).toBe(2);
  });

  it('tells an outdated preparation, a write gate and an unreachable server apart', async () => {
    const cases: [Error, string][] = [
      [new GatewayRejectedError(409, 'preparation_outdated', { title: 't', hint: 'h' }), 'outdated'],
      [new GatewayRejectedError(403, 'sign_in_required'), 'sign-in'],
      [new GatewayRejectedError(403, 'cross_site_request'), 'cross-site'],
      [new GatewayRejectedError(502, 'preparation_refused', { title: 't', hint: 'h' }), 'refused'],
      [new GatewayUnreachableError(), 'unreachable'],
    ];
    for (const [error, reason] of cases) {
      const gateway = new FakeGateway();
      gateway.prepareError = error;
      expect(await new RepositoryPreparation(gateway).prepare(readiness)).toMatchObject({ kind: 'failed', reason });
    }
  });

  it('lets a programming error go up', async () => {
    const gateway = new FakeGateway();
    const bug = new RangeError('bug');
    gateway.prepareError = bug;
    await expect(new RepositoryPreparation(gateway).prepare(readiness)).rejects.toBe(bug);
  });
});
