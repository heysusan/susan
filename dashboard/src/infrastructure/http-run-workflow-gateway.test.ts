import { firstValueFrom } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { HttpRunWorkflowGateway } from './http-run-workflow-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const payload = {
  project: 'park', workflow: 'deploy', retrievedAt: '2026-10-27T09:00:00Z', omittedFields: ['capture'],
  definition: {
    name: 'deploy', version: '1.0.0', description: '', initial: 'build',
    inputs: [{ name: 'target', type: 'string', default: 'dev' }],
    steps: [{ name: 'build', type: 'step', command: 'make', on_success: 'done' }, { name: 'done', type: 'terminal', status: 'success' }],
  },
  stepStates: [{ name: 'build', status: 'completed' }, { name: 'done', status: 'failed' }],
};

describe('HttpRunWorkflowGateway', () => {
  it('maps the definition of the API to the model of the editor, keeping the order of the steps', async () => {
    const calls: string[] = [];
    const gateway = new HttpRunWorkflowGateway('/api', async (url) => (calls.push(String(url)), json(payload)));
    const got = await firstValueFrom(gateway.workflowOf('r/1'));
    expect(calls).toEqual(['/api/runs/r%2F1/workflow']);
    expect(Object.keys(got.workflow.steps)).toEqual(['build', 'done']);
    expect(got.workflow.steps['build']).toEqual({ type: 'step', command: 'make', on_success: 'done' });
    expect(got.workflow.initial).toBe('build');
    expect(got.workflow.inputs).toEqual([{ name: 'target', type: 'string', default: 'dev' }]);
    expect(got.workflow.meta).toEqual({ name: 'deploy', version: '1.0.0' });
    expect(got).toMatchObject({ project: 'park', workflowName: 'deploy', omittedFields: ['capture'], retrievedAt: new Date('2026-10-27T09:00:00Z') });
    expect(got.stepStates).toEqual({ build: 'completed', done: 'failed' });
  });

  it('keeps the stable code of a problem, and null when there is none', async () => {
    const hasNoServer = new HttpRunWorkflowGateway('/api', async () => json({ code: 'run_has_no_server' }, 409));
    await expect(firstValueFrom(hasNoServer.workflowOf('r'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 409, code: 'run_has_no_server' });
    const html = new HttpRunWorkflowGateway('/api', async () => new Response('<html>', { status: 502 }));
    await expect(firstValueFrom(html.workflowOf('r'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 502, code: null });
  });

  it('keeps the detail of a problem, so the operator case can be told apart', async () => {
    const detail = 'The run comes from the workflow operator, which keeps no workflow definition, and the dashboard does not hold the file of this workflow.';
    const gateway = new HttpRunWorkflowGateway('/api', async () => json({ code: 'run_has_no_server', detail }, 409));
    await expect(firstValueFrom(gateway.workflowOf('r'))).rejects.toMatchObject({ constructor: GatewayRejectedError, code: 'run_has_no_server', detail });
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new TypeError('network');
    const gateway = new HttpRunWorkflowGateway('/api', async () => { throw cause; });
    await expect(firstValueFrom(gateway.workflowOf('r'))).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
