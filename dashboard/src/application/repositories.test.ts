import { NEVER, of, throwError, type Observable } from 'rxjs';
import { describe, expect, it } from 'vitest';
import type { ForgeRepository } from '../domain/repositories';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import { RepositoryCatalog, type RepositoriesGateway } from './repositories';

const repo = (fullName: string, project: string | null = null): ForgeRepository => ({
  fullName, owner: fullName.split('/')[0] ?? '', name: fullName.split('/')[1] ?? '', private: false, archived: false, mirror: false, empty: false, project,
});

class Gateway implements RepositoriesGateway {
  reads = 0;
  constructor(private readonly answer: () => Observable<readonly ForgeRepository[]>) {}
  all = (): Observable<readonly ForgeRepository[]> => {
    this.reads++;
    return this.answer();
  };
}

describe('RepositoryCatalog', () => {
  it('reads the repositories once and gives their directory', async () => {
    const gateway = new Gateway(() => of([repo('acme/api'), repo('heysusan/susan-dev', 'susan')]));
    const catalog = new RepositoryCatalog(gateway);
    const directory = await catalog.load();
    expect(directory.loaded).toBe(true);
    expect(directory.names).toEqual(['acme/api', 'heysusan/susan-dev']);
    expect(directory.repositoryOf.get('susan')).toBe('heysusan/susan-dev');
    await catalog.load();
    expect(gateway.reads).toBe(1);
  });

  it.each([
    ['unreachable', new GatewayUnreachableError()],
    ['rejected', new GatewayRejectedError(500, null)],
  ])('gives the unloaded directory when the server is %s, and reads again next time', async (_, error) => {
    let fail = true;
    const gateway = new Gateway(() => (fail ? throwError(() => error) : of([repo('acme/api')])));
    const catalog = new RepositoryCatalog(gateway);
    expect((await catalog.load()).loaded).toBe(false);
    fail = false;
    expect((await catalog.load()).names).toEqual(['acme/api']);
    expect(gateway.reads).toBe(2);
  });

  it('lets an unexpected error through', async () => {
    const bug = new RangeError('bug');
    const catalog = new RepositoryCatalog(new Gateway(() => throwError(() => bug)));
    await expect(catalog.load()).rejects.toBe(bug);
  });

  it('shares one read between concurrent callers', async () => {
    const gateway = new Gateway(() => NEVER);
    const catalog = new RepositoryCatalog(gateway);
    void catalog.load();
    void catalog.load();
    expect(gateway.reads).toBe(1);
  });
});
