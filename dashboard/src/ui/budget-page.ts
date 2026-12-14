import { BehaviorSubject, type Observable } from 'rxjs';
import type { BudgetLoad } from '../application/budget';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { type BudgetReading, type CapChange, formatEuros, formatTokens, gaugeOf, InvalidAmountError } from '../domain/budget';
import { meter } from './budget-gauge';
import { LOAD_FAILED, NO_FORM, NOT_AN_AMOUNT, SAVED, unknownProject, writeFailure } from './budget-messages';
import { SHEET } from './budget-page-style';
import { budgetBoard } from './budget-services';
import { h } from './dom';
import { BUDGET_STATE } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';

type PageView = { readonly kind: 'loading' } | { readonly kind: 'failed' } | BudgetLoad;
type Field = 'euros' | 'tokens';

const localWrites = (): boolean => document.documentElement.dataset['localWrites'] === 'true';
const projectOfPage = (): string => new URLSearchParams(location.search).get('project') ?? '';

const changedAt = new Intl.DateTimeFormat('fr-FR', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });
const KIND: Record<CapChange['kind'], string> = { euros: 'Plafond en euros', tokens: 'Plafond en jetons' };

function capText(kind: CapChange['kind'], value: number | null): string {
  if (value === null) {
    return 'aucun';
  }
  return kind === 'euros' ? formatEuros(value) : formatTokens(value);
}

/** « 26 nov. 2026, 09:30 UTC · local · Plafond en euros : 50,00 € → 80,00 € ». */
function historyLine(c: CapChange): string {
  return `${changedAt.format(new Date(c.at))} UTC · ${c.author} · ${KIND[c.kind]} : ${capText(c.kind, c.old)} → ${capText(c.kind, c.new)}`;
}

/** Valeur d'un champ du formulaire pour un plafond : vide quand il n'est pas fixé, euros tirés des micros. */
function fieldValue(field: Field, cap: number | null): string {
  if (cap === null) {
    return '';
  }
  return field === 'euros' ? String(cap / 1_000_000) : String(cap);
}

/** <nexus-budget-page> : la jauge, le formulaire des plafonds mensuels, les runs arrêtés pour budget et l'historique d'un projet. */
export class BudgetPageElement extends ReactiveElement<PageView> {
  static override sheets = [POSITRONIC_SHEET, SHEET];

  private readonly project = projectOfPage();
  private readonly view = new BehaviorSubject<PageView>({ kind: 'loading' });
  private readonly main = h('main');
  private readonly heading = h('h2', {}, `Budget de ${this.project}`);
  private readonly gauge = h('div', {});
  private readonly writeSlot = h('div', {});
  private readonly runs = h('section', {});
  private readonly history = h('section', {});
  private readonly inputs = new Map<Field, HTMLInputElement>();
  private readonly errors = new Map<Field, HTMLElement>();
  private readonly formStatus = h('p', { class: 'status', role: 'status', id: 'caps-status' });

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
    try {
      this.view.next(await budgetBoard().load(this.project));
    } catch (error) {
      if (!(error instanceof GatewayRejectedError || error instanceof GatewayUnreachableError)) {
        throw error;
      }
      this.view.next({ kind: 'failed' });
    }
  }

  protected render(view: PageView): void {
    switch (view.kind) {
      case 'loading':
        this.main.replaceChildren(this.heading, h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement du budget…'));
        return;
      case 'failed':
        this.main.replaceChildren(this.heading, h('div', { class: 'problem', role: 'alert' }, h('p', {}, LOAD_FAILED)));
        return;
      case 'unknown-project':
        this.main.replaceChildren(
          this.heading,
          h('div', { class: 'problem', role: 'alert' }, h('p', {}, unknownProject(view.project)), h('p', {}, h('a', { href: './' }, 'Voir la liste des runs'))),
        );
        return;
      case 'refused':
        this.main.replaceChildren(this.heading, h('div', { class: 'problem', role: 'alert' }, h('p', {}, h('strong', {}, view.title)), h('p', {}, view.hint)));
        return;
      case 'loaded':
        this.showReading(view.reading);
    }
  }

  private showReading(reading: BudgetReading): void {
    const gauge = gaugeOf({ project: reading.project, reading });
    this.gauge.replaceChildren(
      ...(gauge.kind === 'caps' ? gauge.caps.map(meter) : [h('p', {}, `${BUDGET_STATE.unset.glyph} ${BUDGET_STATE.unset.label}`)]),
    );
    if (this.writeSlot.firstChild === null) {
      this.writeSlot.replaceChildren(
        h('section', {}, h('h3', {}, 'Plafonds mensuels'), localWrites() ? this.buildForm(reading) : h('p', { class: 'notice', role: 'status' }, NO_FORM)),
      );
    }
    this.runs.replaceChildren(
      h('h3', {}, 'Runs arrêtés pour budget ce mois-ci'),
      reading.cancelledRuns.length === 0
        ? h('p', { class: 'empty' }, 'Aucun run arrêté pour budget ce mois-ci.')
        : h('ul', {}, ...reading.cancelledRuns.map((id) => h('li', {}, h('a', { href: `runs/${encodeURIComponent(id)}` }, `Run ${id}`)))),
    );
    this.history.replaceChildren(
      h('h3', {}, 'Historique des plafonds'),
      reading.history.length === 0
        ? h('p', { class: 'empty' }, 'Aucun plafond fixé jusqu’ici.')
        : h('ul', {}, ...reading.history.map((c) => h('li', {}, historyLine(c)))),
    );
    if (this.main.firstChild !== this.heading || this.main.childNodes.length !== 5) {
      this.main.replaceChildren(this.heading, this.gauge, this.writeSlot, this.runs, this.history);
    }
  }

  private buildForm(reading: BudgetReading): HTMLFormElement {
    const row = (field: Field, label: string, mode: string, cap: number | null): HTMLElement => {
      const input = h('input', {
        id: `${field}-input`,
        name: field,
        inputmode: mode,
        autocomplete: 'off',
        value: fieldValue(field, cap),
        'aria-describedby': `${field}-hint`,
      });
      const error = h('p', { class: 'error', id: `${field}-error` });
      this.inputs.set(field, input);
      this.errors.set(field, error);
      return h(
        'div',
        {},
        h('label', { for: input.id }, label),
        input,
        h('p', { class: 'hint', id: `${field}-hint` }, 'Laissez le champ vide pour retirer ce plafond.'),
        error,
      );
    };
    const form = h(
      'form',
      { novalidate: '' },
      row('euros', 'Plafond mensuel en euros', 'decimal', reading.euros.cap),
      row('tokens', 'Plafond mensuel en jetons', 'numeric', reading.tokens.cap),
      h('button', { type: 'submit' }, 'Enregistrer les plafonds'),
      this.formStatus,
    );
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      void this.save();
    });
    return form;
  }

  private value(field: Field): string {
    return this.inputs.get(field)?.value ?? '';
  }

  private clearErrors(): void {
    this.formStatus.textContent = '';
    this.formStatus.className = 'status';
    for (const [field, input] of this.inputs) {
      input.removeAttribute('aria-invalid');
      input.setAttribute('aria-describedby', `${field}-hint`);
      this.errors.get(field)!.textContent = '';
    }
  }

  /** Signale `text` sur chaque champ que `concerned` désigne. */
  private flag(concerned: (input: HTMLInputElement) => boolean, text: string): void {
    for (const [field, input] of this.inputs) {
      if (concerned(input)) {
        input.setAttribute('aria-invalid', 'true');
        input.setAttribute('aria-describedby', `${field}-hint ${field}-error`);
        this.errors.get(field)!.textContent = text;
      }
    }
  }

  private failWrite(text: string): void {
    this.formStatus.className = 'status problem';
    this.formStatus.setAttribute('role', 'alert');
    this.formStatus.textContent = text;
  }

  private async save(): Promise<void> {
    this.clearErrors();
    this.formStatus.setAttribute('role', 'status');
    try {
      const saved = await budgetBoard().setCaps(this.project, { euros: this.value('euros'), tokens: this.value('tokens') });
      switch (saved.kind) {
        case 'saved':
          for (const input of this.inputs.values()) input.defaultValue = input.value;
          this.formStatus.textContent = SAVED;
          this.view.next({ kind: 'loaded', reading: saved.reading });
          return;
        case 'refused':
          // ponytail: the refusal names no field; it goes on the fields changed since the last reading.
          this.flag((input) => input.value !== input.defaultValue, `${saved.title} ${saved.hint}`);
          return;
        case 'unknown-project':
          this.view.next(saved);
      }
    } catch (error) {
      if (error instanceof InvalidAmountError) {
        this.flag((input) => input.value.trim() === error.text, NOT_AN_AMOUNT);
      } else if (error instanceof GatewayRejectedError) {
        this.failWrite(writeFailure(error.code));
      } else if (error instanceof GatewayUnreachableError) {
        this.failWrite(writeFailure(null));
      } else {
        throw error;
      }
    }
  }
}
