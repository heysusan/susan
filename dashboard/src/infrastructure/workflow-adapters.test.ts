// @vitest-environment node
import { GraphRenderingError, NotAWorkflowError, WorkflowSyntaxError } from '../application/errors';
import { JsYamlCodec } from './workflow-yaml';
import { VizGraphRenderer } from './viz-renderer';

const codec = new JsYamlCodec();

const yaml = `name: demo
version: "1.0.0"
description: Un workflow
inputs:
  - name: target
    type: string
    validation:
      enum: [dev, prod]
states:
  initial: build
  build:
    type: step
    command: echo {{.inputs.target}}
    outputs_extra:
      kept: true
    on_success: done
  done:
    type: terminal
    status: success
`;

describe('JsYamlCodec', () => {
  it('reads the model and keeps what it does not edit', () => {
    const wf = codec.parse(yaml);
    expect(wf.initial).toBe('build');
    expect(Object.keys(wf.steps)).toEqual(['build', 'done']);
    expect(wf.meta).toEqual({ name: 'demo', version: '1.0.0', description: 'Un workflow' });
    expect(wf.inputs[0]?.['validation']).toEqual({ enum: ['dev', 'prod'] });
    expect(wf.steps['build']?.['outputs_extra']).toEqual({ kept: true });
  });

  it('writes a document that reads back to the same model', () => {
    const wf = codec.parse(yaml);
    expect(codec.parse(codec.dump(wf))).toEqual(wf);
  });

  it('writes no inputs key when there is no input', () => {
    const wf = codec.parse('states:\n  initial: a\n  a:\n    type: terminal\n');
    expect(codec.dump(wf)).not.toContain('inputs');
  });

  it('reports the line where unreadable YAML stops, with the cause', () => {
    expect.assertions(3);
    try {
      codec.parse('a: [');
    } catch (error) {
      expect(error).toBeInstanceOf(WorkflowSyntaxError);
      expect((error as WorkflowSyntaxError).line).toBe(2);
      expect((error as WorkflowSyntaxError).cause).toBeDefined();
    }
  });

  it.each([
    ['just a string', 'no-states'],
    ['name: x\n', 'no-states'],
    ['states:\n  a:\n    type: terminal\n', 'no-initial'],
    ['states:\n  initial: a\n  a: nope\n', 'bad-step'],
  ])('refuses %j as not a workflow (%s)', (text, reason) => {
    expect.assertions(2);
    try {
      codec.parse(text);
    } catch (error) {
      expect(error).toBeInstanceOf(NotAWorkflowError);
      expect((error as NotAWorkflowError).reason).toBe(reason);
    }
  });
});

describe('VizGraphRenderer', () => {
  it('draws a DOT graph as SVG with one titled node per step', async () => {
    const svg = await new VizGraphRenderer().render('digraph{"a" -> "b"}');
    expect(svg).toContain('<svg');
    expect(svg).toContain('<title>a</title>');
    expect(svg).toContain('<title>a&#45;&gt;b</title>');
  });

  it('turns a DOT syntax error into a GraphRenderingError that keeps the cause', async () => {
    const error = await new VizGraphRenderer().render('digraph{').then(
      () => null,
      (e: unknown) => e,
    );
    expect(error).toBeInstanceOf(GraphRenderingError);
    expect((error as GraphRenderingError).cause).toBeDefined();
  });
});
