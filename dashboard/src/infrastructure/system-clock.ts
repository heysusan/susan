import type { Clock } from '../application/ports';

/** Driven Adapter : l'horloge du navigateur. */
export const systemClock: Clock = { now: () => new Date() };
