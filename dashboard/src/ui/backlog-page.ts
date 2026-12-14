import { BehaviorSubject, combineLatest, map, type Observable, type Subscription } from 'rxjs';
import type { BacklogCard, BacklogView } from '../application/backlog';
import type { View } from '../application/usecases';
import { cardActions, CHANGE_NAME, isTypedChangeName, prefilledChangeNameOf, type BacklogItem, type LastRun, type Priority } from '../domain/backlog';
import { projectChoice, projectLabel, UNLOADED_REPOSITORIES, type RepositoryDirectory } from '../domain/repositories';
import { backlogFailure, CHANGE_INVALID, CHANGE_TAKEN, CHANGE_UNTYPED, NO_LOCAL_WRITES, NO_PROJECT, notStarted, TITLE_REQUIRED, UNTYPED_NAME } from './backlog-messages';
import { SHEET } from './backlog-page-style';
import { backlogBoard, backlogFeed } from './backlog-services';
import { budgetHref } from './budget-gauge';
import { h, keyed, type Child } from './dom';
import { ItemEdits } from './item-edits';
import { ACTION, ACTION_ICON, BLOCKED, ITEM_STATUS, runHref, STATUS, STOPPED_FOR_BUDGET } from './labels';
import { iconLabel } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { problem } from './problem';
import { fillRepositoryList, projectChoiceError, REPOSITORY_LIST_ID, repositoryList } from './project-field';
import { ReactiveElement } from './reactive-element';
import { repositoryCatalog } from './repositories-services';

interface Page {
  readonly backlog: View<BacklogView>;
  /** Les cartes dont l'action attend sa réponse, et le message d'échec de chaque carte. */
  readonly busy: ReadonlySet<string>;
  readonly messages: ReadonlyMap<string, string>;
  /** The repositories of the forge, unloaded until read: the choices of « Projet » and the names shown on the cards. */
  readonly repositories: RepositoryDirectory;
}

const PRIORITIES: readonly Priority[] = ['P0', 'P1', 'P2', 'P3'];

/** Ce que le serveur a écrit sur `<html>` : la page est-elle servie en local, et quel projet valide son dépôt. */
const localWrites = (): boolean => document.documentElement.dataset['localWrites'] === 'true';

/** Un statut lisible : le glyphe caché aux technologies d'assistance, le libellé lu. */
export const status = (glyph: string, label: string, css = ''): HTMLElement => h('span', { class: css }, h('span', { 'aria-hidden': 'true' }, glyph), ` ${label}`);

/**
 * <nexus-backlog-page> : « Backlog », le formulaire « Nouvelle idée » et une carte par idée (`backlog` ou `ready`),
 * avec « Prêt » et « Rédiger le change ».
 */
export class BacklogPageElement extends ReactiveElement<Page> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private readonly busy$ = new BehaviorSubject<ReadonlySet<string>>(new Set());
  private readonly messages$ = new BehaviorSubject<ReadonlyMap<string, string>>(new Map());
  private readonly repositories$ = new BehaviorSubject<RepositoryDirectory>(UNLOADED_REPOSITORIES);
  private readonly repositoryList = repositoryList();
  private following: Subscription | null = null;
  private readonly edits = new ItemEdits({ assign: (item, project) => void this.assign(item, project), close: (item, reason) => void this.close(item, reason) });

  private readonly stateSlot = h('div');
  private readonly list = h('div', { class: 'cards' });
  private readonly gauges = h('div', { class: 'gauges' });
  private readonly localNotice = h('div');
  private readonly form = h('form', { novalidate: '' });
  private readonly captureMessage = h('p', { class: 'message err', role: 'alert', hidden: '' });
  private readonly submit = h('button', { type: 'submit', class: 'pos-button primary' }, 'Ajouter l’idée');
  private readonly fields = {
    title: h('input', { type: 'text', id: 'idea-title', autocomplete: 'off' }),
    description: h('textarea', { id: 'idea-description', rows: '3' }),
    project: h('input', { type: 'text', id: 'idea-project', required: '', autocomplete: 'off', list: REPOSITORY_LIST_ID, spellcheck: 'false' }),
    priority: h('select', { id: 'idea-priority' }, ...PRIORITIES.map((p) => h('option', p === 'P2' ? { value: p, selected: '' } : { value: p }, p))),
    change: h('input', { type: 'text', id: 'idea-change', autocomplete: 'off', spellcheck: 'false' }),
  };
  /** Le nom du change suit le titre tant que vous ne l'avez pas saisi vous-même. */
  private changeEdited = false;

  private get board() {
    return backlogBoard();
  }

  protected state$(): Observable<Page> {
    return combineLatest([this.board.state$(), this.busy$, this.messages$, this.repositories$]).pipe(
      map(([backlog, busy, messages, repositories]) => ({ backlog, busy, messages, repositories })),
    );
  }

  override connectedCallback(): void {
    super.connectedCallback();
    this.following?.unsubscribe();
    this.following = this.board.follow(backlogFeed());
    void this.board.refresh();
    void repositoryCatalog().load().then((d) => this.repositories$.next(d));
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.following?.unsubscribe();
    this.following = null;
  }

  protected override mount(): void {
    const { title, description, project, priority, change } = this.fields;
    title.addEventListener('input', () => {
      if (!this.changeEdited) {
        change.value = prefilledChangeNameOf(title.value);
      }
    });
    change.addEventListener('input', () => {
      this.changeEdited = change.value !== '';
    });
    this.form.append(
      field('Titre', title),
      field('Description', description),
      field('Projet', project),
      this.repositoryList,
      field('Priorité', priority),
      field('Nom du change', change),
      this.captureMessage,
      h('div', {}, this.submit),
    );
    this.form.addEventListener('submit', (e) => {
      e.preventDefault();
      void this.capture();
    });
    this.root.append(
      h('section', { class: 'pos-card' }, h('h2', {}, 'Nouvelle idée'), this.form),
      h(
        'section',
        { class: 'pos-card' },
        h('h2', {}, 'Idées'),
        h('p', { class: 'lead' }, 'Une idée au statut « Idée » attend sa rédaction ; « Prêt » la confirme une fois son change accepté.'),
        this.localNotice,
        this.stateSlot,
      ),
    );
  }

  protected render({ backlog, busy, messages, repositories }: Page): void {
    fillRepositoryList(this.repositoryList, repositories);
    this.edits.repositories = repositories;
    if (localWrites() === (this.localNotice.firstChild !== null)) {
      this.localNotice.replaceChildren(...(localWrites() ? [] : [h('p', { class: 'notice', role: 'status' }, NO_LOCAL_WRITES)]));
    }
    if (backlog.kind === 'loading') {
      this.stateSlot.replaceChildren(h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement des idées…'));
      return;
    }
    if (backlog.kind === 'failed') {
      this.stateSlot.replaceChildren(problem('La liste des idées', backlog.reason, () => void this.board.refresh()));
      return;
    }
    if (backlog.value.cards.length === 0) {
      this.stateSlot.replaceChildren(h('p', { class: 'empty', role: 'status' }, 'Aucune idée en attente. Saisissez-en une dans « Nouvelle idée ».'));
      return;
    }
    // ponytail: le contenu d'une carte est reconstruit à chaque rendu ; garder le focus d'un bouton si un lecteur d'écran le demande.
    keyed(
      this.list,
      backlog.value.cards,
      (c) => c.item.id,
      () => h('article', { class: 'pos-card idea' }),
      (node, c) => node.replaceChildren(...this.card(c, busy.has(c.item.id), messages.get(c.item.id), repositories)),
    );
    const projects = [...new Set(backlog.value.cards.flatMap((c) => (c.item.project === null ? [] : [c.item.project])))];
    keyed(
      this.gauges,
      projects,
      (p) => p,
      (p) => h('nexus-budget-gauge' as 'div', { project: p }),
      () => undefined,
    );
    if (this.stateSlot.firstChild !== this.gauges) {
      this.stateSlot.replaceChildren(this.gauges, this.list);
    }
  }

  private card({ item, lastRun }: BacklogCard, busy: boolean, message: string | undefined, repositories: RepositoryDirectory): Node[] {
    const page = { localWrites: localWrites(), repositories };
    const actions = cardActions(item, lastRun, page);
    const itemStatus = h('dd', {}, status(ITEM_STATUS[item.status].glyph, ITEM_STATUS[item.status].label));
    if (item.blocked) {
      itemStatus.append(' ', status(BLOCKED.glyph, BLOCKED.label, 'blocked'));
    }
    if (item.stoppedForBudget === true && item.project !== null) {
      itemStatus.append(
        ' ',
        status(STOPPED_FOR_BUDGET.glyph, STOPPED_FOR_BUDGET.label, 'stopped-for-budget'),
        ' ',
        h('a', { href: budgetHref(item.project) }, 'Voir le budget'),
      );
    }
    const buttons: HTMLButtonElement[] = [];
    if (actions.confirm) {
      buttons.push(button(ACTION.confirm, ACTION_ICON.confirm, busy, () => void this.confirm(item)));
    }
    if (actions.draft || actions.draftDisabledReason !== null) {
      buttons.push(button(ACTION.draft, ACTION_ICON.draft, busy || !actions.draft, () => void this.draft(item), 'primary'));
    }
    const notes = [
      ...(actions.draftDisabledReason === 'no-project' ? [NO_PROJECT] : []),
      ...(actions.draftDisabledReason === 'untyped-name' ? [UNTYPED_NAME] : []),
    ];
    return [
      h('h3', {}, item.title),
      h(
        'dl',
        {},
        h('dt', {}, 'Priorité'), h('dd', {}, item.priority),
        h('dt', {}, 'Projet'), h('dd', {}, projectLabel(item.project, repositories) ?? 'Aucun'),
        h('dt', {}, 'Change'), h('dd', {}, item.change ?? 'Aucun'),
        h('dt', {}, "Statut de l'idée"), itemStatus,
        h('dt', {}, 'Dernier run'), h('dd', {}, ...lastRunView(lastRun)),
      ),
      ...(item.runs.length === 0 ? [] : [h('nexus-cost-detail' as 'div', { item: item.id })]),
      ...(buttons.length === 0 ? [] : [h('div', { class: 'actions' }, ...buttons)]),
      ...notes.map((n) => h('p', { class: 'message' }, n)),
      ...this.edits.of(item, busy),
      ...(message === undefined ? [] : [h('p', { class: 'message err', role: 'alert' }, message)]),
    ];
  }

  private async confirm(item: BacklogItem): Promise<void> {
    this.setBusy(item.id, true);
    const outcome = await this.board.confirm(item.id);
    this.setMessage(item.id, outcome.kind === 'failed' ? backlogFailure(outcome.reason, item.change) : null);
    this.setBusy(item.id, false);
  }

  private async draft(item: BacklogItem): Promise<void> {
    this.setBusy(item.id, true);
    const outcome = await this.board.draft(item);
    const message = outcome.kind === 'started' ? null : outcome.kind === 'not-started' ? notStarted(outcome.refusal) : backlogFailure(outcome.reason, item.change);
    this.setMessage(item.id, message);
    this.setBusy(item.id, false);
  }

  private async assign(item: BacklogItem, project: string): Promise<void> {
    this.setBusy(item.id, true);
    const outcome = await this.board.assignProject(item.id, project);
    this.setMessage(item.id, outcome.kind === 'failed' ? backlogFailure(outcome.reason, item.change) : null);
    this.setBusy(item.id, false);
  }

  private async close(item: BacklogItem, reason: string): Promise<void> {
    this.setBusy(item.id, true);
    const outcome = await this.board.close(item.id, reason);
    this.setMessage(item.id, outcome.kind === 'failed' ? backlogFailure(outcome.reason, item.change) : null);
    this.setBusy(item.id, false);
  }

  private async capture(): Promise<void> {
    const { title, description, project, priority, change } = this.fields;
    const backlog = this.board.current;
    const taken = backlog.kind === 'ready' && backlog.value.takenChanges.has(change.value);
    const chosen = projectChoice(project.value, this.repositories$.value);
    const errors: [HTMLElement, string | null][] = [
      [title, title.value.trim() === '' ? TITLE_REQUIRED : null],
      [project, projectChoiceError(chosen)],
      [change, !CHANGE_NAME.test(change.value) ? CHANGE_INVALID : !isTypedChangeName(change.value) ? CHANGE_UNTYPED : taken ? CHANGE_TAKEN : null],
    ];
    errors.forEach(([control, error]) => markField(control, error));
    const invalid = errors.find(([, error]) => error !== null);
    if (invalid !== undefined || chosen.kind !== 'chosen') {
      (invalid?.[0] ?? project).focus();
      return;
    }
    this.captureMessage.hidden = true;
    this.submit.disabled = true;
    const outcome = await this.board.capture({
      title: title.value.trim(),
      description: description.value.trim(),
      project: chosen.project,
      priority: priority.value as Priority,
      change: change.value,
    });
    this.submit.disabled = false;
    if (outcome.kind === 'failed') {
      this.captureMessage.textContent = backlogFailure(outcome.reason, change.value);
      this.captureMessage.hidden = false;
      return;
    }
    this.form.reset();
    this.changeEdited = false;
  }

  private setBusy(id: string, busy: boolean): void {
    const next = new Set(this.busy$.value);
    if (busy) next.add(id);
    else next.delete(id);
    this.busy$.next(next);
  }

  private setMessage(id: string, message: string | null): void {
    const next = new Map(this.messages$.value);
    if (message === null) next.delete(id);
    else next.set(id, message);
    this.messages$.next(next);
  }
}

/** Un champ avec son libellé visible et la place de son message d'erreur. */
function field(label: string, control: HTMLElement): HTMLElement {
  return h('div', {}, h('label', { for: control.id }, label), control, h('p', { class: 'error', id: `${control.id}-error`, hidden: '' }));
}

/** Marque un champ invalide et le relie à son message, ou retire la marque. */
function markField(control: HTMLElement, error: string | null): void {
  const message = control.parentElement!.querySelector<HTMLElement>('.error')!;
  message.textContent = error ?? '';
  message.hidden = error === null;
  if (error === null) {
    control.removeAttribute('aria-invalid');
    control.removeAttribute('aria-describedby');
  } else {
    control.setAttribute('aria-invalid', 'true');
    control.setAttribute('aria-describedby', message.id);
  }
}

export function lastRunView(run: LastRun): Child[] {
  if (run.kind === 'none') {
    return ['Aucun run'];
  }
  const link = h('a', { href: runHref(run.id) }, `Run ${run.id}`);
  switch (run.kind) {
    case 'listed':
      return [status(STATUS[run.status].glyph, STATUS[run.status].label, `status-${run.status}`), ' ', link];
    case 'launched':
      return [status(STATUS.pending.glyph, STATUS.pending.label, 'status-pending'), ' ', link];
    case 'not-found':
      return ['Run introuvable ', link];
  }
}

function button(label: string, icon: string, disabled: boolean, onClick: () => void, cls = ''): HTMLButtonElement {
  const el = h('button', { type: 'button', class: `pos-button ${cls}`.trim() }, ...iconLabel(icon, label));
  el.disabled = disabled;
  el.addEventListener('click', onClick);
  return el;
}
