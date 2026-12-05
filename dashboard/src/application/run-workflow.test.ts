import { firstValueFrom, of, throwError, toArray } from 'rxjs';
import type { RunWorkflow } from '../domain/run-workflow';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import { ShowRunWorkflow } from './run-workflow';

const value: RunWorkflow = {
  workflow: { meta: { name: 'deploy' }, inputs: [], initial: 'build', steps: { build: { type: 'step' } } },
  project: 'park', workflowName: 'deploy', retrievedAt: new Date('2026-10-27T09:00:00Z'), omittedFields: [], stepStates: { build: 'completed' },
};

const views = (error: unknown) => firstValueFrom(new ShowRunWorkflow({ workflowOf: () => throwError(() => error) }).execute('r1').pipe(toArray()));

describe('ShowRunWorkflow', () => {
  it('goes from loading to the workflow', async () => {
    const seen = await firstValueFrom(new ShowRunWorkflow({ workflowOf: () => of(value) }).execute('r1').pipe(toArray()));
    expect(seen).toEqual([{ kind: 'loading' }, { kind: 'ready', value }]);
  });

  it.each([
    ['run_not_found', 404, 'run-not-found'],
    ['run_has_no_server', 409, 'run-has-no-server'],
    ['server_not_registered', 409, 'server-not-registered'],
    ['workflow_not_found', 404, 'workflow-not-found'],
    ['server_unreachable', 502, 'server-unreachable'],
  ] as const)('tells %s apart from the other causes', async (code, status, reason) => {
    expect(await views(new GatewayRejectedError(status, code))).toEqual([{ kind: 'loading' }, { kind: 'failed', reason }]);
  });

  it('tells a run of the operator whose workflow the dashboard does not hold from a run of the states folder', async () => {
    const operator = new GatewayRejectedError(409, 'run_has_no_server', null, { detail: 'The run comes from the workflow operator, which keeps no workflow definition, and the dashboard does not hold the file of this workflow.' });
    const statesFolder = new GatewayRejectedError(409, 'run_has_no_server', null, { detail: 'The run does not come from a registered awf serve server: it was read from the states folder only.' });
    expect((await views(operator))[1]).toEqual({ kind: 'failed', reason: 'workflow-not-held' });
    expect((await views(statesFolder))[1]).toEqual({ kind: 'failed', reason: 'run-has-no-server' });
  });

  it('says the dashboard itself did not answer, or had a problem, when the cause is not one of the above', async () => {
    expect((await views(new GatewayUnreachableError()))[1]).toEqual({ kind: 'failed', reason: 'unreachable' });
    expect((await views(new GatewayRejectedError(500, 'internal_error')))[1]).toEqual({ kind: 'failed', reason: 'rejected' });
    expect((await views(new GatewayRejectedError(502, null)))[1]).toEqual({ kind: 'failed', reason: 'rejected' });
  });

  it('lets a bug through instead of showing a misleading message', async () => {
    await expect(views(new RangeError('bug'))).rejects.toBeInstanceOf(RangeError);
  });
});
