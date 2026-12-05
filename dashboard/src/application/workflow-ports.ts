import type { Workflow } from '../domain/workflow';

/** Passage entre le texte YAML et le modèle. `parse` lève `WorkflowSyntaxError` ou `NotAWorkflowError`. */
export interface WorkflowCodec {
  parse(text: string): Workflow;
  dump(workflow: Workflow): string;
}

/** Dessine un graphe DOT en SVG (balisage). Lève `GraphRenderingError` si le DOT ne peut pas être dessiné. */
export interface GraphRenderer {
  render(dot: string): Promise<string>;
}

/** Où garder le brouillon d'une session à l'autre. `load` rend `null` s'il n'y en a pas ou si le stockage est indisponible. */
export interface DraftStore {
  load(): string | null;
  save(yaml: string): void;
}
