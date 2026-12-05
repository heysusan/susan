import { h } from './dom';
import { failureMessage } from './labels';
import type { LoadFailure } from '../application/usecases';

/** Bloc d'erreur lisible : quoi, pourquoi, quoi faire, avec un bouton pour réessayer. */
export function problem(subject: string, reason: LoadFailure, retry: () => void): HTMLElement {
  const m = failureMessage(subject, reason);
  const button = h('button', { type: 'button' }, 'Réessayer');
  button.addEventListener('click', retry);
  return h('div', { class: 'problem', role: 'alert' }, h('p', {}, h('strong', {}, m.what)), h('p', {}, `${m.why} ${m.todo}`), ...(reason === 'not-found' ? [] : [button]));
}
