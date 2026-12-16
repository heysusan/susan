/** Le serveur ne répond pas (réseau coupé, service arrêté). */
export class GatewayUnreachableError extends Error {
  constructor(options?: { cause?: unknown }) {
    super('The dashboard server did not answer.', options);
    this.name = 'GatewayUnreachableError';
  }
}

/** Ce que l'opérateur a dit de son refus d'un démarrage ou d'une reprise, écrit pour la personne qui lance le run. */
export interface OperatorRefusal {
  /** Le code stable du refus (`factory_runtime_missing`…), quand le serveur le donne. */
  readonly code?: string;
  readonly title: string;
  readonly hint: string;
}

/**
 * Le serveur a répondu par un échec. `code` est le code stable du Problem, s'il existe ; `refusal`, le refus de l'opérateur qu'il relaie ;
 * `detail`, le texte du Problem, pour départager deux cas d'un même code ; `field`, le champ refusé d'un formulaire. Jamais affiché tel quel.
 */
export class GatewayRejectedError extends Error {
  readonly detail: string | null;
  readonly field: string | null;
  /** The tooling paths the branch changes, with the code `tooling_changed`; empty otherwise. */
  readonly paths: readonly string[];

  constructor(
    readonly status: number,
    readonly code: string | null,
    readonly refusal: OperatorRefusal | null = null,
    options?: { cause?: unknown; detail?: string; field?: string; paths?: readonly string[] },
  ) {
    super('The dashboard server rejected the request.', options);
    this.name = 'GatewayRejectedError';
    this.detail = options?.detail ?? null;
    this.field = options?.field ?? null;
    this.paths = options?.paths ?? [];
  }
}

export class RunNotFoundError extends Error {
  constructor(readonly runId: string, options?: { cause?: unknown }) {
    super('No run has this identifier.', options);
    this.name = 'RunNotFoundError';
  }
}

/** Le texte n'est pas du YAML lisible. `line` est la ligne (à partir de 1) où la lecture s'arrête, si elle est connue. */
export class WorkflowSyntaxError extends Error {
  constructor(readonly line: number | null, options?: { cause?: unknown }) {
    super('The text is not readable YAML.', options);
    this.name = 'WorkflowSyntaxError';
  }
}

/** Le YAML est lisible mais ne décrit pas un workflow : `states` ou son étape initiale manque, ou une étape n'est pas une table. */
export class NotAWorkflowError extends Error {
  constructor(readonly reason: 'no-states' | 'no-initial' | 'bad-step', options?: { cause?: unknown }) {
    super('The YAML does not describe a workflow.', options);
    this.name = 'NotAWorkflowError';
  }
}

/** Le moteur de graphe n'a pas pu dessiner le DOT (lien vers une étape absente, moteur non chargé). */
export class GraphRenderingError extends Error {
  constructor(options?: { cause?: unknown }) {
    super('The graph could not be drawn.', options);
    this.name = 'GraphRenderingError';
  }
}
