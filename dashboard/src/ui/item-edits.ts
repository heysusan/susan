import type { BacklogItem } from '../domain/backlog';
import { projectChoice, UNLOADED_REPOSITORIES, type RepositoryDirectory } from '../domain/repositories';
import { CLOSE_WARNING } from './backlog-messages';
import { h } from './dom';
import { ASSIGN_ICON, CLOSE_ICON, iconLabel, KEEP_ICON } from './positronic/icons';
import { projectChoiceError, REPOSITORY_LIST_ID } from './project-field';

/** What a page does with an edit of a card: it sends it, then shows its outcome on the card. */
export interface ItemEditActions {
  assign(item: BacklogItem, project: string): void;
  close(item: BacklogItem, reason: string): void;
}

interface Part {
  item: BacklogItem;
  readonly project: HTMLFormElement;
  readonly closing: HTMLElement;
  readonly controls: readonly (HTMLButtonElement | HTMLInputElement)[];
}

let ids = 0;

/**
 * « Attribuer un projet » and « Fermer » of the cards of a page. The nodes of each item are kept across renders, so that a
 * typed project or an open confirmation stays while the page reads the items again.
 */
export class ItemEdits {
  // ponytail: one entry per item seen during the life of the page; prune it if a page ever holds thousands of items.
  private readonly parts = new Map<string, Part>();

  /** The repositories of the forge that a project must name; the page sets them once read. */
  repositories: RepositoryDirectory = UNLOADED_REPOSITORIES;

  constructor(private readonly actions: ItemEditActions) {}

  /** The nodes of the card: the project form while the item has none, then « Fermer » or its confirmation. */
  of(item: BacklogItem, busy: boolean): Node[] {
    let part = this.parts.get(item.id);
    if (part === undefined) {
      part = this.build(item);
      this.parts.set(item.id, part);
    }
    part.item = item;
    part.controls.forEach((c) => (c.disabled = busy));
    return item.project === null ? [part.project, part.closing] : [part.closing];
  }

  private build(item: BacklogItem): Part {
    const id = `edit-${++ids}`;
    const input = h('input', { type: 'text', id: `${id}-project`, autocomplete: 'off', list: REPOSITORY_LIST_ID, spellcheck: 'false' });
    const error = h('p', { class: 'error', id: `${id}-project-error`, hidden: '' });
    const assign = h('button', { type: 'submit', class: 'pos-chip' }, ...iconLabel(ASSIGN_ICON, 'Attribuer'));
    const project = h(
      'form',
      { novalidate: '' },
      h('div', {}, h('label', { for: input.id }, 'Attribuer un projet'), input, error),
      h('div', { class: 'offer' }, assign),
    );

    const reason = h('input', { type: 'text', id: `${id}-reason`, autocomplete: 'off' });
    const close = h('button', { type: 'button', class: 'pos-chip' }, ...iconLabel(CLOSE_ICON, 'Fermer'));
    const confirm = h('button', { type: 'button', class: 'pos-chip' }, ...iconLabel(CLOSE_ICON, 'Confirmer la fermeture'));
    const keep = h('button', { type: 'button', class: 'pos-chip' }, ...iconLabel(KEEP_ICON, 'Garder l’idée'));
    const confirmation = h(
      'div',
      { hidden: '' },
      h('p', { class: 'message' }, CLOSE_WARNING),
      h('div', {}, h('label', { for: reason.id }, 'Raison de la fermeture (facultative)'), reason),
      h('div', { class: 'offer' }, confirm, keep),
    );
    const closing = h('div', {}, close, confirmation);

    const part: Part = { item, project, closing, controls: [assign, close, confirm, keep, input, reason] };
    const open = (on: boolean): void => {
      close.hidden = on;
      confirmation.hidden = !on;
    };
    project.addEventListener('submit', (e) => {
      e.preventDefault();
      const choice = projectChoice(input.value, this.repositories);
      const problem = projectChoiceError(choice);
      error.textContent = problem ?? '';
      error.hidden = problem === null;
      if (choice.kind !== 'chosen') {
        input.setAttribute('aria-invalid', 'true');
        input.setAttribute('aria-describedby', error.id);
        input.focus();
        return;
      }
      input.removeAttribute('aria-invalid');
      input.removeAttribute('aria-describedby');
      this.actions.assign(part.item, choice.project);
    });
    close.addEventListener('click', () => {
      open(true);
      reason.focus();
    });
    keep.addEventListener('click', () => {
      open(false);
      close.focus();
    });
    confirm.addEventListener('click', () => this.actions.close(part.item, reason.value.trim()));
    return part;
  }
}
