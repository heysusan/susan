import { BehaviorSubject, combineLatest, map, type Observable } from 'rxjs';
import type { ServersState } from '../application/servers';
import type { Server } from '../domain/server';
import { h, keyed } from './dom';
import { formatTime } from './labels';
import { problem } from './problem';
import { DELETE_ICON, iconLabel } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { serversBoard } from './servers-services';
import { failedRegistration, failedRemoval, NAME_REQUIRED, refusedMessage, UNREACHABLE, URL_REQUIRED } from './servers-messages';
import { SHEET } from './servers-page-style';
import type { Notice } from './workflow-messages';

/** Ce que la saisie du formulaire a de mauvais, champ par champ, et le résultat de l'envoi en cours. */
interface FormState {
  readonly errors: { readonly name?: string; readonly url?: string; readonly form?: string };
  readonly submitting: boolean;
}

interface View {
  readonly servers: ServersState;
  readonly notice: Notice | null;
  readonly form: FormState;
}

const NOTICE_MS = 8000;

/**
 * <nexus-servers-page> : la liste des serveurs AWF enregistrés, leur joignabilité, et le formulaire pour en enregistrer.
 * Ses deux contrôles sont dans l'en-tête de la carte qui porte la liste.
 */
export class ServersPageElement extends ReactiveElement<View> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private readonly notice$ = new BehaviorSubject<Notice | null>(null);
  private readonly form$ = new BehaviorSubject<FormState>({ errors: {}, submitting: false });
  private noticeTimer: ReturnType<typeof setTimeout> | undefined;
  private shownNotice: Notice | null = null;
  private pendingFocus: string | null = null;

  private readonly noticeSlot = h('div');
  private readonly checkButton = button('Vérifier à nouveau', () => this.check(), { 'data-key': 'check' });
  private readonly stateSlot = h('div');
  private readonly tbody = h('tbody');
  private readonly table = h(
    'table',
    {},
    h('caption', { class: 'sr-only' }, 'Serveurs AWF enregistrés, dans l\'ordre d\'enregistrement'),
    h('thead', {}, h('tr', {}, ...['Projet', 'Adresse', 'État', ''].map((t) => h('th', { scope: 'col' }, t)))),
    this.tbody,
  );
  private readonly fields = {
    name: field('name', 'Nom du projet', 'Le projet que sert le serveur, par exemple park. Un nom par serveur.', { type: 'text', maxlength: '64', required: '' }),
    url: field('url', 'Adresse', 'L\'adresse d\'awf serve, par exemple http://127.0.0.1:2511.', { type: 'url', inputmode: 'url', required: '' }),
  };
  private readonly formError = h('p', { class: 'form-error', role: 'alert', hidden: '' });
  private readonly submitButton = button('Enregistrer', () => undefined, { type: 'submit', class: 'primary', 'data-key': 'submit' });

  private get board() {
    return serversBoard();
  }

  protected state$(): Observable<View> {
    return combineLatest([this.board.state$(), this.notice$, this.form$]).pipe(map(([servers, notice, form]) => ({ servers, notice, form })));
  }

  override connectedCallback(): void {
    super.connectedCallback();
    this.check();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    clearTimeout(this.noticeTimer);
  }

  /** Pose une fois la zone d'avis, la carte de la liste et son en-tête, le tableau et le formulaire d'enregistrement. */
  protected override mount(): void {
    const form = h(
      'form',
      { novalidate: '' },
      this.fields.name.box,
      this.fields.url.box,
      this.formError,
      h('div', { class: 'submit' }, this.submitButton),
    );
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      void this.submit();
    });
    this.root.append(
      this.noticeSlot,
      h(
        'section',
        { class: 'pos-card' },
        h(
          'header',
          { class: 'pos-card-header' },
          h('h2', {}, 'Serveurs AWF'),
          h('div', { class: 'pos-card-tools' }, this.checkButton, button('Enregistrer un serveur', () => this.focusForm(), { 'data-key': 'goto-form' })),
        ),
        h('p', { class: 'lead' }, "Un serveur AWF est un awf serve lancé dans le dossier d'un projet : il ne sert que ce projet. Enregistrez ici le serveur de chaque projet que vous voulez suivre : ses runs apparaissent dans le tableau de bord, avec le nom du projet."),
        this.stateSlot,
      ),
      h('section', { id: 'enregistrer' }, h('h2', {}, 'Enregistrer un serveur'), form),
    );
  }

  protected render({ servers, notice, form }: View): void {
    if (notice !== this.shownNotice) {
      this.shownNotice = notice;
      this.noticeSlot.replaceChildren(...(notice === null ? [] : [this.notice(notice)]));
    }
    this.checkButton.textContent = servers.checking ? 'Vérification…' : 'Vérifier à nouveau';
    this.checkButton.disabled = servers.checking;
    this.listBody(servers);
    this.updateForm(form);
    const wanted = this.pendingFocus;
    this.pendingFocus = null;
    if (wanted !== null) {
      this.root.querySelector<HTMLElement>(`[data-key="${wanted}"]`)?.focus();
    }
  }

  // ── Liste ────────────────────────────────────────────────────────────────

  private listBody({ list, checking }: ServersState): void {
    if (list.kind === 'loading') {
      const bar = (cls: string): HTMLElement => h('span', { class: `skeleton-bar ${cls}`, 'aria-hidden': 'true' });
      this.stateSlot.replaceChildren(h(
        'div',
        { role: 'status', 'aria-busy': 'true' },
        h('p', { class: 'sr-only' }, 'Chargement des serveurs…'),
        ...[0, 1].map(() => h('div', { class: 'skeleton-row', 'aria-hidden': 'true' }, bar('w-name'), bar('w-url'), bar('w-state'))),
      ));
      return;
    }
    if (list.kind === 'failed') {
      this.stateSlot.replaceChildren(problem('La liste des serveurs', list.reason, () => this.check()));
      return;
    }
    if (list.value.length === 0) {
      this.stateSlot.replaceChildren(h(
        'div',
        { class: 'empty', role: 'status' },
        h('p', { class: 'empty-title' }, 'Aucun serveur enregistré'),
        h('p', {}, "Lancez awf serve dans le dossier d'un projet, puis enregistrez son adresse ci-dessous. Par défaut, il écoute sur le port 2511."),
        h('code', {}, 'awf serve --port 2511'),
      ));
      return;
    }
    this.table.setAttribute('aria-busy', String(checking));
    keyed(this.tbody, list.value, (s) => s.id, () => this.row(), (node, s) => this.updateRow(node, s));
    if (this.stateSlot.firstChild !== this.table) {
      this.stateSlot.replaceChildren(this.table);
    }
  }

  private row(): HTMLElement {
    return h('tr', {}, h('th', { scope: 'row' }), h('td', { class: 'url' }, h('code')), h('td', { class: 'state-cell' }), h('td', { class: 'actions' }, h('button', { type: 'button', class: 'danger' }, ...iconLabel(DELETE_ICON, 'Retirer'))));
  }

  private updateRow(tr: Element, server: Server): void {
    tr.querySelector('th')!.textContent = server.name;
    tr.querySelector('code')!.textContent = server.url;
    tr.querySelector('.state-cell')!.replaceChildren(this.state(server));
    const remove = tr.querySelector<HTMLButtonElement>('.actions button')!;
    remove.dataset['key'] = `remove:${server.id}`;
    remove.setAttribute('aria-label', `Retirer le serveur ${server.name}`);
    remove.onclick = () => void this.removeServer(server);
  }

  /** Le glyphe et le texte portent l'état : la couleur seule ne le dit pas. */
  private state({ reachability }: Server): HTMLElement {
    switch (reachability.state) {
      case 'reachable':
        return h('div', {}, h('span', { class: 'state state-reachable' }, '✓ Joignable'), h('p', { class: 'hint' }, `Vérifié à ${formatTime(reachability.checkedAt)}.`));
      case 'unreachable':
        return h('div', {}, h('span', { class: 'state state-unreachable' }, '✕ Injoignable'), h('p', { class: 'hint' }, UNREACHABLE[reachability.reason ?? 'unknown']));
      case 'unknown':
        return h('div', {}, h('span', { class: 'state state-unknown' }, '○ Pas encore vérifié'));
    }
  }

  // ── Formulaire d'enregistrement ──────────────────────────────────────────

  /** L'état d'envoi et les erreurs arrivent en place : aucun champ n'est remplacé, la saisie et le focus restent. */
  private updateForm({ errors, submitting }: FormState): void {
    for (const key of ['name', 'url'] as const) {
      const { input, error } = this.fields[key];
      const message = errors[key];
      error.hidden = message === undefined;
      error.textContent = message ?? '';
      input.setAttribute('aria-describedby', message === undefined ? `h-${key}` : `h-${key} e-${key}`);
      if (message === undefined) {
        input.removeAttribute('aria-invalid');
      } else {
        input.setAttribute('aria-invalid', 'true');
      }
    }
    this.formError.hidden = errors.form === undefined;
    this.formError.textContent = errors.form ?? '';
    this.submitButton.textContent = submitting ? 'Enregistrement…' : 'Enregistrer';
    this.submitButton.disabled = submitting;
  }

  // ── Actions ──────────────────────────────────────────────────────────────

  /** Relit la liste, ce qui sonde chaque serveur. Les échecs connus s'affichent dans la liste ; une erreur de programmation remonte. */
  private check(): void {
    void this.board.refresh();
  }

  private focusForm(): void {
    this.root.querySelector<HTMLElement>('#enregistrer')?.scrollIntoView({ block: 'start' });
    this.root.querySelector<HTMLElement>('[data-key="name"]')?.focus();
  }

  private async submit(): Promise<void> {
    const name = this.fields.name.input.value.trim();
    const url = this.fields.url.input.value.trim();
    const errors = { ...(name === '' ? { name: NAME_REQUIRED } : {}), ...(url === '' ? { url: URL_REQUIRED } : {}) };
    if (errors.name !== undefined || errors.url !== undefined) {
      this.pendingFocus = errors.name !== undefined ? 'name' : 'url';
      this.form$.next({ errors, submitting: false });
      return;
    }
    this.form$.next({ errors: {}, submitting: true });
    const outcome = await this.board.register(name, url);
    switch (outcome.kind) {
      case 'registered':
        this.fields.name.input.value = '';
        this.fields.url.input.value = '';
        this.pendingFocus = 'name';
        this.form$.next({ errors: {}, submitting: false });
        this.notify({ kind: 'ok', text: `Le serveur « ${outcome.server.name} » est enregistré. Sa joignabilité est en cours de vérification.` }, 5000);
        return;
      case 'refused':
        this.pendingFocus = outcome.field;
        this.form$.next({ errors: { [outcome.field]: refusedMessage(outcome) }, submitting: false });
        return;
      case 'failed':
        this.form$.next({ errors: { form: failedRegistration(outcome.reason) }, submitting: false });
        return;
    }
  }

  /** Le retrait ne demande pas de confirmation : il s'annule, en réenregistrant le même serveur. */
  private async removeServer(server: Server): Promise<void> {
    const outcome = await this.board.remove(server.id);
    if (outcome === null) {
      return;
    }
    if (outcome.kind === 'failed') {
      this.notify({ kind: 'err', text: failedRemoval(server.name, outcome.reason) });
      return;
    }
    this.notify(
      {
        kind: 'ok',
        text: `Le serveur « ${server.name} » est retiré.`,
        action: { label: 'Annuler', run: () => void this.restore(server) },
      },
      NOTICE_MS,
    );
  }

  private async restore(server: Server): Promise<void> {
    const outcome = await this.board.register(server.name, server.url);
    this.notify(
      outcome.kind === 'registered'
        ? { kind: 'ok', text: `Le serveur « ${server.name} » est de nouveau enregistré.` }
        : { kind: 'err', text: `Le serveur « ${server.name} » n'a pas pu être remis dans la liste. Enregistrez-le de nouveau avec le formulaire ci-dessous.` },
      5000,
    );
  }

  /** Construit à chaque nouvel avis seulement : l'animation d'entrée ne rejoue pas à chaque rendu. */
  private notice(notice: Notice): HTMLElement {
    return h(
      'div',
      { class: `notice ${notice.kind} enter`, role: notice.kind === 'err' ? 'alert' : 'status' },
      h('span', {}, notice.text),
      ...(notice.action === undefined ? [] : [button(notice.action.label, notice.action.run, { 'data-key': 'notice:action' })]),
    );
  }

  /** Un message de succès disparaît seul ; un message d'erreur reste jusqu'à ce qu'il soit remplacé. */
  private notify(notice: Notice | null, ms = 5000): void {
    clearTimeout(this.noticeTimer);
    this.notice$.next(notice);
    if (notice?.kind === 'ok') {
      this.noticeTimer = setTimeout(() => this.notice$.next(null), ms);
    }
  }
}

/** Un champ du formulaire, son aide et son message d'erreur, construits une fois. */
function field(key: 'name' | 'url', label: string, help: string, attrs: Record<string, string>): { box: HTMLElement; input: HTMLInputElement; error: HTMLElement } {
  const input = h('input', { ...attrs, id: `f-${key}`, 'data-key': key, autocomplete: 'off', spellcheck: 'false', 'aria-describedby': `h-${key}` });
  const error = h('p', { class: 'error', id: `e-${key}`, hidden: '' });
  const box = h('div', { class: 'field' }, h('label', { for: `f-${key}` }, label), input, h('p', { class: 'help', id: `h-${key}` }, help), error);
  return { box, input, error };
}

function button(label: string, onClick: () => void, attrs: Record<string, string> = {}): HTMLButtonElement {
  const el = h('button', { type: 'button', ...attrs }, label);
  el.addEventListener('click', onClick);
  return el;
}
