export type RequestKind = 'decision' | 'validation' | 'failure-triage';

/** Une question qu'un run pose à une personne. Le run est suspendu tant qu'elle n'a pas de réponse. */
export interface AgentRequest {
  readonly id: string;
  readonly itemId: string;
  readonly runId: string;
  readonly kind: RequestKind;
  readonly question: string;
  readonly options: readonly string[];
  /** L'option appliquée à l'échéance quand l'action est réversible. */
  readonly recommended: string | null;
  readonly resumeStep: string;
  /** Rang de la question dans le run : la réponse arrive dans l'entrée `reponse_<rang>`. */
  readonly sequence: number;
  readonly state: 'open' | 'answered';
  readonly response: string | null;
  readonly deadline: Date;
  /** L'échéance est passée et la demande attend encore une réponse. */
  readonly overdue: boolean;
}
