import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { RunWorkflowGateway } from '../application/run-workflow';
import type { StepStatus } from '../domain/run';
import type { RunWorkflow } from '../domain/run-workflow';
import type { Input, Step, Workflow } from '../domain/workflow';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

/** La définition de l'API (étapes en liste, dans l'ordre du flux) vers le modèle de l'éditeur. */
function toWorkflow(d: Schemas['WorkflowDefinition']): Workflow {
  const steps: Record<string, Step> = {};
  for (const { name, ...fields } of d.steps) {
    steps[name] = fields as Step;
  }
  return {
    meta: { name: d.name, ...(d.version === '' ? {} : { version: d.version }), ...(d.description === '' ? {} : { description: d.description }) },
    inputs: d.inputs as Input[],
    initial: d.initial,
    steps,
  };
}

function toRunWorkflow(r: Schemas['RunWorkflow']): RunWorkflow {
  return {
    workflow: toWorkflow(r.definition),
    project: r.project,
    workflowName: r.workflow,
    retrievedAt: new Date(r.retrievedAt),
    omittedFields: r.omittedFields,
    stepStates: Object.fromEntries(r.stepStates.map((s): [string, StepStatus] => [s.name, s.status])),
  };
}

/** Driven Adapter : lit le workflow d'un run par l'API décrite par api/openapi.yaml. */
export class HttpRunWorkflowGateway implements RunWorkflowGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  workflowOf = (runId: string): Observable<RunWorkflow> => from(this.read(runId));

  private async read(runId: string): Promise<RunWorkflow> {
    let response: Response;
    try {
      response = await this.fetcher(`${this.baseUrl}/runs/${encodeURIComponent(runId)}/workflow`, { headers: { Accept: 'application/json, application/problem+json' } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      const { code, detail } = await problemOf(response);
      throw new GatewayRejectedError(response.status, code, null, detail === null ? {} : { detail });
    }
    return toRunWorkflow((await response.json()) as Schemas['RunWorkflow']);
  }
}

async function problemOf(response: Response): Promise<{ code: string | null; detail: string | null }> {
  try {
    const body = (await response.json()) as Partial<Schemas['Problem']>;
    return { code: typeof body.code === 'string' ? body.code : null, detail: typeof body.detail === 'string' ? body.detail : null };
  } catch {
    return { code: null, detail: null }; // corps absent ou non JSON : le statut HTTP suffit
  }
}
