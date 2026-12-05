/** Pourquoi un serveur ne répond pas, dans les termes d'un opérateur. */
export type UnreachableReason = 'timeout' | 'refused' | 'not_awf' | 'tls' | 'plaintext';

/** Résultat du dernier sondage. `unknown` : le serveur vient d'être enregistré et n'a pas encore été sondé. */
export type Reachability =
  | { readonly state: 'reachable'; readonly checkedAt: Date }
  | { readonly state: 'unreachable'; readonly reason: UnreachableReason | null; readonly checkedAt: Date }
  | { readonly state: 'unknown'; readonly checkedAt: Date };

/** Un serveur `awf serve` enregistré. Son nom est celui du projet qu'il sert. */
export interface Server {
  readonly id: string;
  readonly name: string;
  readonly url: string;
  readonly registeredAt: Date;
  readonly reachability: Reachability;
}
