import { firstValueFrom } from 'rxjs';
import { describe, expect, it } from 'vitest';
import { GatewayRejectedError } from '../application/errors';
import { HttpPreparationGateway } from './http-preparation-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const recording = (answer: () => Response) => {
  const calls: [string, RequestInit | undefined][] = [];
  const gateway = new HttpPreparationGateway('/api', async (url, init) => {
    calls.push([String(url), init]);
    return answer();
  });
  return { calls, gateway };
};

const readiness = {
  repository: 'acme/shop', branch: 'trunk', ready: false,
  checks: [{ id: 'gitignore', ok: false, detail: 'Il manque /.awf/status/.', manual: false }],
  proposal: [{ path: '.gitignore', action: 'update', summary: 'Ajoute /.awf/status/.' }],
};

describe('HttpPreparationGateway', () => {
  it('reads the readiness of a repository with a GET whose owner and name are encoded', async () => {
    const { calls, gateway } = recording(() => json(readiness));
    expect(await firstValueFrom(gateway.readiness('acme co/shop'))).toEqual(readiness);
    expect(calls[0]![0]).toBe('/api/repositories/acme%20co/shop/readiness');
  });

  it('posts the confirmed files, without content, and reads the commit', async () => {
    const { calls, gateway } = recording(() => json({ committed: true, commit: 'c0ffee', branch: 'trunk', files: [] }, 201));
    const got = await firstValueFrom(gateway.prepare('acme/shop', [{ path: '.gitignore', action: 'update' }]));
    expect(got).toEqual({ branch: 'trunk', commit: 'c0ffee' });
    expect(calls[0]![0]).toBe('/api/repositories/acme/shop/preparation');
    expect(calls[0]![1]?.method).toBe('POST');
    expect(JSON.parse(String(calls[0]![1]?.body))).toEqual({ files: [{ path: '.gitignore', action: 'update' }] });
  });

  it('gives no commit when the repository lacked nothing', async () => {
    const { gateway } = recording(() => json({ committed: false, branch: 'trunk', files: [] }));
    expect(await firstValueFrom(gateway.prepare('acme/shop', []))).toEqual({ branch: 'trunk', commit: null });
  });

  it('keeps the code and the refusal of a 409 preparation_outdated', async () => {
    const refusal = { code: 'preparation_outdated', title: 'Le dépôt a changé', hint: 'Relisez.' };
    const { gateway } = recording(() => json({ code: 'preparation_outdated', refusal }, 409));
    await expect(firstValueFrom(gateway.prepare('acme/shop', []))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 409, code: 'preparation_outdated', refusal });
  });
});
