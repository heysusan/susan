import type { MilestoneList } from '../application/kanban';
import type { Priority } from '../domain/backlog';
import type { KanbanItem, Milestone } from '../domain/kanban';
import { MILESTONES_LOADING, milestonesUnavailable, milestonesUnread, NO_REPOSITORY_MILESTONES } from './board-messages';
import { h } from './dom';

/** What a page does with a change made in the panel « Modifier » of a card. */
export interface PlanEditActions {
  setPriority(item: KanbanItem, priority: Priority): void;
  setMilestone(item: KanbanItem, milestone: Milestone | null): void;
  /** The milestones of a repository, or null when they cannot be read. */
  milestones(repository: string): Promise<MilestoneList | null>;
}

const PRIORITIES: readonly Priority[] = ['P0', 'P1', 'P2', 'P3'];

/** The milestones of the repository of a card as the panel knows them. */
type Choices = { readonly kind: 'closed' } | { readonly kind: 'loading' } | { readonly kind: 'read'; readonly list: MilestoneList | null };

interface Part {
  item: KanbanItem;
  open: boolean;
  choices: Choices;
  /** What the options of `milestone` were last built from; null before the first build. */
  built: string | null;
  readonly toggle: HTMLButtonElement;
  readonly panel: HTMLElement;
  readonly priority: HTMLSelectElement;
  readonly milestoneField: HTMLElement;
  readonly milestone: HTMLSelectElement;
  readonly note: HTMLElement;
}

let ids = 0;

/** The title of a milestone in a choice; one the forge no longer lists has no title. */
export const milestoneTitle = (m: Milestone): string => (m.title === '' ? 'Milestone inconnue' : m.title);

/**
 * The disclosure « Modifier » of the cards of the board: a priority select and a milestone select, saved on change. The nodes
 * of each item are kept across renders, so that an open panel and the focus of a select stay while the board is read again.
 * The selects are never disabled while a change is saved: a focused control that becomes disabled loses its focus.
 */
export class PlanEdits {
  // ponytail: one entry per item seen during the life of the page, as ItemEdits.
  private readonly parts = new Map<string, Part>();

  constructor(private readonly actions: PlanEditActions) {}

  /** The toggle and the panel of the card, in step with the item as the page shows it. */
  of(item: KanbanItem): Node[] {
    let part = this.parts.get(item.id);
    if (part === undefined) {
      part = this.build(item);
      this.parts.set(item.id, part);
    }
    part.item = item;
    this.sync(part);
    return [part.toggle, part.panel];
  }

  private build(item: KanbanItem): Part {
    const id = `plan-${++ids}`;
    const toggle = h('button', { type: 'button', class: 'pos-chip plan-toggle', 'aria-expanded': 'false', 'aria-controls': id }, 'Modifier');
    const priority = h('select', { id: `${id}-priority` }, ...PRIORITIES.map((p) => h('option', { value: p }, p)));
    const milestone = h('select', { id: `${id}-milestone` });
    const milestoneField = h('div', { class: 'plan-field' }, h('label', { for: milestone.id }, 'Milestone'), milestone);
    const note = h('p', { class: 'plan-note', role: 'status' });
    const panel = h('div', { class: 'plan', id, hidden: '' }, h('div', { class: 'plan-field' }, h('label', { for: priority.id }, 'Priorité'), priority), milestoneField, note);
    const part: Part = { item, open: false, choices: { kind: 'closed' }, built: null, toggle, panel, priority, milestoneField, milestone, note };

    toggle.addEventListener('click', () => {
      part.open = !part.open;
      if (part.open) void this.load(part);
      else part.choices = { kind: 'closed' };
      this.sync(part);
    });
    priority.addEventListener('change', () => {
      const chosen = PRIORITIES.find((p) => p === priority.value);
      if (chosen !== undefined && chosen !== part.item.priority) this.actions.setPriority(part.item, chosen);
    });
    milestone.addEventListener('change', () => {
      const chosen = milestone.value === '' ? null : (this.offered(part).find((m) => String(m.id) === milestone.value) ?? null);
      if ((chosen?.id ?? null) !== (part.item.milestone?.id ?? null)) this.actions.setMilestone(part.item, chosen);
    });
    return part;
  }

  /** Reads the milestones of the repository of the card at each opening; the board keeps the lists it read. */
  private async load(part: Part): Promise<void> {
    const repository = part.item.repository;
    if (repository === null) return;
    part.choices = { kind: 'loading' };
    const list = await this.actions.milestones(repository);
    if (part.open && part.choices.kind === 'loading') {
      part.choices = { kind: 'read', list };
      this.sync(part);
    }
  }

  /** The milestones a card may take: the open ones of its repository, and its own even when closed or unknown. */
  private offered(part: Part): Milestone[] {
    const listed = part.choices.kind === 'read' && part.choices.list !== null ? part.choices.list.milestones.filter((m) => m.state === 'open') : [];
    const own = part.item.milestone;
    return own === null || listed.some((m) => m.id === own.id) ? listed : [...listed, own];
  }

  private sync(part: Part): void {
    const { item, choices } = part;
    part.toggle.setAttribute('aria-expanded', String(part.open));
    part.toggle.setAttribute('aria-label', `Modifier la priorité et la milestone de « ${item.title} »`);
    part.panel.hidden = !part.open;
    part.priority.value = item.priority;

    const repository = item.repository;
    if (repository === null) part.milestoneField.remove();
    else if (part.milestoneField.parentNode !== part.panel) part.note.before(part.milestoneField);
    const offered = this.offered(part);
    const signature = offered.map((m) => `${m.id}=${milestoneTitle(m)}`).join('\n');
    if (signature !== part.built) {
      part.built = signature;
      part.milestone.replaceChildren(h('option', { value: '' }, 'Sans milestone'), ...offered.map((m) => h('option', { value: String(m.id) }, milestoneTitle(m))));
    }
    part.milestone.value = item.milestone === null ? '' : String(item.milestone.id);
    const unread = choices.kind === 'read' && (choices.list === null || choices.list.state === 'unavailable');
    part.milestone.disabled = choices.kind !== 'read' || unread;

    let note = '';
    if (!part.open) note = '';
    else if (repository === null) note = NO_REPOSITORY_MILESTONES;
    else if (choices.kind === 'loading') note = MILESTONES_LOADING;
    else if (choices.kind === 'read' && choices.list === null) note = milestonesUnread(repository);
    else if (choices.kind === 'read' && choices.list?.state === 'unavailable') note = milestonesUnavailable(repository);
    part.note.textContent = note;
    part.note.hidden = note === '';
  }
}
