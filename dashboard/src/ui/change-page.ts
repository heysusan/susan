import { BehaviorSubject, firstValueFrom, type Observable } from 'rxjs';
import type { ReviewLoad } from '../application/change';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { branchUrl } from '../domain/forge-links';
import { groupFindings, type ReviewFinding, type ReviewRecord } from '../domain/review';
import { invalidWaiverField, type Waiver, type WaiverField, type WaiverForm } from '../domain/waiver';
import type { ChangeItem } from '../infrastructure/http-change-gateway';
import {
  FIELD_ERROR,
  LOAD_FAILED,
  LOCAL_WRITES,
  NO_CHANGE,
  NO_ITEM,
  NO_REVIEW,
  NO_WAIVER,
  recorded,
  REVIEW_FAILED,
  UNREADABLE,
  WAIVERS_FAILED,
  WRITE_FAILED,
} from './change-messages';
import { SHEET } from './change-page-style';
import { changeServices } from './change-services';
import { h } from './dom';
import { reviewStatusLabel, severityLabel } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';

type ReviewView = ReviewLoad | { readonly kind: 'failed' };

type PageView =
  | { readonly kind: 'loading' }
  | { readonly kind: 'failed'; readonly text: string }
  | { readonly kind: 'no-change'; readonly item: ChangeItem }
  | { readonly kind: 'loaded'; readonly item: ChangeItem; readonly change: string; readonly review: ReviewView; readonly waivers: readonly Waiver[] | null };

const FIELDS: readonly { readonly name: WaiverField; readonly label: string }[] = [
  { name: 'gate', label: 'Contrôle' },
  { name: 'reason', label: 'Raison' },
  { name: 'days', label: 'Durée en jours' },
  { name: 'author', label: 'Votre nom' },
];

const localWrites = (): boolean => document.documentElement.dataset['localWrites'] === 'true';
const forge = (): string => document.documentElement.dataset['forgeUrl'] ?? '';
const itemOfPage = (): string => new URLSearchParams(location.search).get('item') ?? '';

const day = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' });
/** « 14 janv. 2027 » for 2027-01-14 (UTC). */
const dateText = (ymd: string): string => day.format(new Date(`${ymd}T00:00:00Z`));

/** The value of `read`, or null when the server does not answer or refuses the read. */
async function orNull<T>(read: Promise<T>): Promise<T | null> {
  try {
    return await read;
  } catch (error) {
    if (error instanceof GatewayRejectedError || error instanceof GatewayUnreachableError) {
      return null;
    }
    throw error;
  }
}

function findingItem(f: ReviewFinding): HTMLLIElement {
  const head = [f.reviewer, f.label, f.severity === null ? f.rawSeverity : ''].filter((part) => part !== '').join(' · ');
  return h(
    'li',
    {},
    h('p', { class: 'meta' }, head),
    h('p', {}, h('strong', {}, f.finding)),
    h('p', { class: 'meta' }, `Portée : ${f.scope}`),
    h('p', {}, `Recommandation : ${f.recommendation}`),
  );
}

function waiverItem(w: Waiver): HTMLLIElement {
  return h('li', {}, `${w.gate} · ${w.reason} · ${w.author} · jusqu'au ${dateText(w.expires)} · ${w.valid ? 'Valide' : 'Expirée'}`);
}

/** <nexus-change-page>: the review of the change of an item and the waivers of its gates. */
export class ChangePageElement extends ReactiveElement<PageView> {
  static override sheets = [POSITRONIC_SHEET, SHEET];

  private readonly itemId = itemOfPage();
  private readonly view = new BehaviorSubject<PageView>({ kind: 'loading' });
  private readonly main = h('main');
  private readonly waiverSlot = h('div', {});
  private readonly inputs = new Map<WaiverField, HTMLInputElement>();
  private readonly errors = new Map<WaiverField, HTMLElement>();
  private readonly formStatus = h('p', { class: 'status', role: 'status' });

  protected state$(): Observable<PageView> {
    return this.view;
  }

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
  }

  protected override mount(): void {
    this.root.append(this.main);
  }

  private async load(): Promise<void> {
    if (this.itemId === '') {
      this.view.next({ kind: 'failed', text: NO_ITEM });
      return;
    }
    const { board, gateway } = changeServices();
    const item = await orNull(firstValueFrom(gateway.item(this.itemId)));
    if (item === null) {
      this.view.next({ kind: 'failed', text: LOAD_FAILED });
      return;
    }
    if (item.change === null) {
      this.view.next({ kind: 'no-change', item });
      return;
    }
    const [review, waivers] = await Promise.all([orNull(board.review(this.itemId)), orNull(board.waivers(this.itemId))]);
    this.view.next({ kind: 'loaded', item, change: item.change, review: review ?? { kind: 'failed' }, waivers });
  }

  protected render(view: PageView): void {
    switch (view.kind) {
      case 'loading':
        this.main.replaceChildren(h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement du change…'));
        return;
      case 'failed':
        this.main.replaceChildren(h('div', { class: 'problem', role: 'alert' }, h('p', {}, view.text)));
        return;
      case 'no-change':
        this.main.replaceChildren(h('h2', {}, view.item.title), h('p', { class: 'notice' }, NO_CHANGE));
        return;
      case 'loaded':
        this.showWaivers(view.waivers);
        this.main.replaceChildren(
          h('h2', {}, view.item.title),
          h('p', { class: 'meta' }, 'Change ', h('code', {}, view.change)),
          this.reviewSection(view.item, view.change, view.review),
          h('section', {}, h('h3', {}, 'Contrôles levés'), this.waiverSlot, localWrites() ? this.buildForm(view.change) : h('p', { class: 'notice' }, LOCAL_WRITES)),
        );
    }
  }

  private branchLink(item: ChangeItem, change: string): HTMLElement | string {
    const branch = `docs/propose-${change}`;
    const href = branchUrl(item.repository, branch, forge());
    return href === null ? h('code', {}, branch) : h('a', { href }, branch);
  }

  private reviewSection(item: ChangeItem, change: string, review: ReviewView): HTMLElement {
    const section = h('section', {}, h('h3', {}, 'Relecture'));
    switch (review.kind) {
      case 'none':
        section.append(h('p', {}, NO_REVIEW));
        break;
      case 'failed':
        section.append(h('div', { class: 'problem', role: 'alert' }, h('p', {}, REVIEW_FAILED)));
        break;
      case 'unreadable':
        section.append(h('div', { class: 'problem', role: 'alert' }, h('p', {}, UNREADABLE), h('p', {}, 'Branche de rédaction : ', this.branchLink(item, change))));
        break;
      case 'loaded':
        section.append(...this.recordNodes(item, change, review.record));
    }
    return section;
  }

  private recordNodes(item: ChangeItem, change: string, record: ReviewRecord): Node[] {
    const facts: (Node | string)[] = [h('strong', {}, reviewStatusLabel(record.status ?? ''))];
    if (record.commit !== null) facts.push(' · Commit relu ', h('code', {}, record.commit.slice(0, 7)));
    if (record.run !== null) facts.push(' · Run ', h('code', {}, record.run));
    const nodes: Node[] = [h('p', {}, ...facts), h('p', {}, 'Branche de rédaction : ', this.branchLink(item, change))];
    for (const group of groupFindings(record.findings)) {
      nodes.push(h('h4', {}, severityLabel(group.severity)), h('ul', {}, ...group.findings.map(findingItem)));
    }
    return nodes;
  }

  private showWaivers(waivers: readonly Waiver[] | null): void {
    if (waivers === null) {
      this.waiverSlot.replaceChildren(h('div', { class: 'problem', role: 'alert' }, h('p', {}, WAIVERS_FAILED)));
    } else if (waivers.length === 0) {
      this.waiverSlot.replaceChildren(h('p', { class: 'muted' }, NO_WAIVER));
    } else {
      this.waiverSlot.replaceChildren(h('ul', {}, ...waivers.map(waiverItem)));
    }
  }

  private buildForm(change: string): HTMLFormElement {
    this.inputs.clear();
    this.errors.clear();
    const rows = FIELDS.map(({ name, label }) => {
      const days = name === 'days';
      const input = h('input', {
        id: `waiver-${name}`,
        name,
        type: days ? 'number' : 'text',
        required: '',
        autocomplete: 'off',
        ...(days ? { min: '1', max: '30', value: '30', inputmode: 'numeric' } : {}),
      });
      const error = h('p', { class: 'error', id: `waiver-${name}-error` });
      this.inputs.set(name, input);
      this.errors.set(name, error);
      return h('div', {}, h('label', { for: input.id }, label), input, error);
    });
    const form = h('form', { novalidate: '' }, ...rows, h('button', { type: 'submit', class: 'pos-button primary' }, 'Enregistrer la levée'), this.formStatus);
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      void this.grant(change, form);
    });
    return form;
  }

  private value(field: WaiverField): string {
    return this.inputs.get(field)?.value ?? '';
  }

  private clearErrors(): void {
    this.formStatus.textContent = '';
    this.formStatus.setAttribute('role', 'status');
    for (const [field, input] of this.inputs) {
      input.removeAttribute('aria-invalid');
      input.removeAttribute('aria-describedby');
      this.errors.get(field)!.textContent = '';
    }
  }

  private flag(field: WaiverField): void {
    const input = this.inputs.get(field)!;
    const error = this.errors.get(field)!;
    input.setAttribute('aria-invalid', 'true');
    input.setAttribute('aria-describedby', error.id);
    error.textContent = FIELD_ERROR[field];
  }

  private async grant(change: string, form: HTMLFormElement): Promise<void> {
    this.clearErrors();
    const waiver: WaiverForm = { gate: this.value('gate').trim(), reason: this.value('reason').trim(), days: Number(this.value('days')), author: this.value('author').trim() };
    const invalid = invalidWaiverField(waiver);
    if (invalid !== null) {
      this.flag(invalid);
      return;
    }
    const { board } = changeServices();
    try {
      const outcome = await board.grant(this.itemId, waiver);
      if (outcome.kind === 'refused') {
        this.flag(outcome.field);
        return;
      }
      form.reset();
      this.formStatus.textContent = recorded(change, outcome.waiver.gate, dateText(outcome.waiver.expires));
      this.showWaivers(await orNull(board.waivers(this.itemId)));
    } catch (error) {
      if (!(error instanceof GatewayRejectedError || error instanceof GatewayUnreachableError)) {
        throw error;
      }
      this.formStatus.setAttribute('role', 'alert');
      this.formStatus.textContent = WRITE_FAILED;
    }
  }
}
