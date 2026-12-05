import { dump, load, YAMLException } from 'js-yaml';
import { NotAWorkflowError, WorkflowSyntaxError } from '../application/errors';
import type { WorkflowCodec } from '../application/workflow-ports';
import type { Input, Step, Workflow } from '../domain/workflow';

const isTable = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/** YAML d'un workflow AWF, lu et écrit par js-yaml. `states.initial` devient `Workflow.initial`, et inversement. */
export class JsYamlCodec implements WorkflowCodec {
  parse(text: string): Workflow {
    let document: unknown;
    try {
      document = load(text);
    } catch (error) {
      if (!(error instanceof YAMLException)) {
        throw error;
      }
      throw new WorkflowSyntaxError(error.mark?.line === undefined ? null : error.mark.line + 1, { cause: error });
    }
    if (!isTable(document) || !isTable(document['states'])) {
      throw new NotAWorkflowError('no-states');
    }
    const { initial, ...states } = document['states'];
    if (typeof initial !== 'string') {
      throw new NotAWorkflowError('no-initial');
    }
    const steps: Record<string, Step> = {};
    for (const [name, step] of Object.entries(states)) {
      if (!isTable(step)) {
        throw new NotAWorkflowError('bad-step');
      }
      steps[name] = step as Step;
    }
    const { states: _states, inputs, ...meta } = document;
    return { meta, inputs: Array.isArray(inputs) ? (inputs.filter(isTable) as Input[]) : [], initial, steps };
  }

  dump(workflow: Workflow): string {
    const document = {
      ...workflow.meta,
      ...(workflow.inputs.length === 0 ? {} : { inputs: workflow.inputs }),
      states: { initial: workflow.initial, ...workflow.steps },
    };
    return dump(document, { lineWidth: 120 });
  }
}
