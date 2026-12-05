import type { StepStatus } from './run';
import type { Workflow } from './workflow';

/**
 * Le workflow d'un run, tel que le serveur qui l'a produit le donne maintenant. Ce n'est pas forcément la définition
 * de l'exécution : AWF ne la garde pas, et le workflow a pu changer depuis.
 */
export interface RunWorkflow {
  readonly workflow: Workflow;
  /** Le projet, donc le serveur, qui a produit le run. */
  readonly project: string;
  /** Le nom du workflow du run. */
  readonly workflowName: string;
  readonly retrievedAt: Date;
  /** Champs avancés (hooks, capture…) que la définition a et que l'éditeur ne montre pas. */
  readonly omittedFields: readonly string[];
  /** État de chaque étape que le run a atteinte, par nom d'étape. */
  readonly stepStates: Readonly<Record<string, StepStatus>>;
}
