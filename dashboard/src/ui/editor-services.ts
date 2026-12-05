import { ShowRunWorkflow } from '../application/run-workflow';
import { SAMPLE, WorkflowEditor } from '../application/workflow-editor';
import type { GraphRenderer } from '../application/workflow-ports';
import type { Workflow } from '../domain/workflow';
import { HttpRunWorkflowGateway } from '../infrastructure/http-run-workflow-gateway';
import { LocalStorageDraft } from '../infrastructure/local-storage-draft';
import { VizGraphRenderer } from '../infrastructure/viz-renderer';
import { JsYamlCodec } from '../infrastructure/workflow-yaml';

export interface EditorServices {
  readonly editor: WorkflowEditor;
  readonly renderer: GraphRenderer;
  /** Lecture du workflow d'un run. Absent : l'API du dashboard. */
  readonly runWorkflows?: ShowRunWorkflow;
  /** Fabrique l'éditeur d'un workflow consulté en lecture seule. Absent : un éditeur sans brouillon. */
  readonly viewer?: (workflow: Workflow) => WorkflowEditor;
}

let current: EditorServices | null = null;
let defaultRunWorkflows: ShowRunWorkflow | null = null;

/** Racine de composition de l'éditeur, séparée de `services.ts` : le moteur de graphe n'entre pas dans le bundle du tableau de bord. */
export function configureEditor(services: EditorServices): void {
  current = services;
}

export function editorServices(): EditorServices {
  current ??= { editor: new WorkflowEditor(new JsYamlCodec(), SAMPLE, new LocalStorageDraft()), renderer: new VizGraphRenderer() };
  return current;
}

export function runWorkflows(): ShowRunWorkflow {
  defaultRunWorkflows ??= new ShowRunWorkflow(new HttpRunWorkflowGateway());
  return editorServices().runWorkflows ?? defaultRunWorkflows;
}

/**
 * L'éditeur d'un workflow consulté : jamais celui de la session d'édition, et sans `DraftStore`. Consulter un run
 * ne touche donc ni au workflow en cours d'édition ni au brouillon enregistré dans le navigateur.
 */
export function newViewer(workflow: Workflow): WorkflowEditor {
  return editorServices().viewer?.(workflow) ?? new WorkflowEditor(new JsYamlCodec(), workflow);
}
