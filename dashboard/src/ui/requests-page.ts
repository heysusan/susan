import { BehaviorSubject, combineLatest, firstValueFrom, map, type Observable } from 'rxjs';
import type { AnswerOutcome } from '../application/requests';
import type { View } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import { blockingFindings, type ReviewFinding } from '../domain/review';
import { h, keyed } from './dom';
import { problem } from './problem';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { requestsBoard, reviewReads } from './requests-services';
import { ALREADY_ANSWERED, ANSWER_REQUIRED, ANSWERED, failedAnswer, KIND, NO_ANSWER, NOT_RESUMED, OPTION_LABEL, RESUME_FAILED, RESUMED, REVIEW_DECISION, withRefusal } from './requests-messages';
import { SHEET } from './requests-page-style';
import type { Notice } from './workflow-messages';

interface Page {
  readonly requests: View<readonly AgentRequest[]>;
  readonly notice: Notice | null;
  /** Les demandes dont la réponse part, et celles dont la saisie est refusée, avec la raison. */
  readonly sending: ReadonlySet<string>;
  readonly errors: ReadonlyMap<string, string>;
}

const NOTICE_MS = 8000;

/**
 * <nexus-requests-page> : « À traiter par vous », les demandes ouvertes des runs, par item, avec le formulaire de réponse.
 * Le lien d'une notification est `/requests?request=<id>` : la demande désignée vient en tête, repérée, et reçoit le focus ; sur un
 * téléphone, la page s'ouvre sur elle. L'attribut `request` fait de même, pour les tests et pour un autre point d'entrée.
 */
export class RequestsPageElement extends ReactiveElement<Page> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  static observedAttributes = ['request'];
  private readonly notice$ = new BehaviorSubject<Notice | null>(null);
  private readonly sending$ = new BehaviorSubject<ReadonlySet<string>>(new Set());
  private readonly errors$ = new BehaviorSubject<ReadonlyMap<string, string>>(new Map());
  private noticeTimer: ReturnType<typeof setTimeout> | undefined;
  /** Ce qui a été tapé ou choisi, par demande : conservé quand l'envoi échoue, sans rendu à chaque frappe. */
  private readonly drafts = new Map<string, { choice: string; text: string }>();
  private pendingFocus: string | null = null;
  /** Le focus va une fois sur la demande du lien, pas à chaque rendu : il ne reprend pas la main pendant la saisie. */
  private focusedOnce = false;
  /** The question of a review decision, once its review and its item are read: `update` shows it in place of the pack's. */
  private readonly reviewQuestions = new Map<string, string>();

  private get board() {
    return requestsBoard();
  }

  protected state$(): Observable<Page> {
    return combineLatest([this.board.state$(), this.notice$, this.sending$, this.errors$]).pipe(
      map(([requests, notice, sending, errors]) => ({ requests, notice, sending, errors })),
    );
  }

  attributeChangedCallback(): void {
    this.restart();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    clearTimeout(this.noticeTimer);
  }

  private readonly noticeSlot = h('div');
  private shownNotice: Notice | null = null;
  private readonly stateSlot = h('div');
  private readonly list = h('div', { class: 'requests' });

  protected override mount(): void {
    this.root.append(
      this.noticeSlot,
      h(
        'section',
        { class: 'pos-card' },
        h('header', { class: 'pos-card-header' }, h('h2', {}, 'À traiter par vous'), h('div', { class: 'pos-card-tools' }, button('Actualiser', () => void this.board.refresh(), { 'data-key': 'refresh' }))),
        h('p', { class: 'lead' }, 'Chaque demande est une question posée par un run, arrêté en attendant votre réponse. Il reprend dès que vous répondez.'),
        this.stateSlot,
      ),
    );
  }

  protected render({ requests, notice, sending, errors }: Page): void {
    if (notice !== this.shownNotice) {
      this.shownNotice = notice;
      this.noticeSlot.replaceChildren(...(notice === null ? [] : [this.notice(notice)]));
    }
    this.body(requests, sending, errors);
    const wanted = this.pendingFocus;
    this.pendingFocus = null;
    if (wanted !== null) {
      [...this.root.querySelectorAll<HTMLElement>('[data-key]')].find((c) => c.dataset['key'] === wanted)?.focus();
    } else if (!this.focusedOnce) {
      const linked = this.root.querySelector<HTMLElement>('article.linked input');
      if (linked !== null) {
        this.focusedOnce = true;
        linked.scrollIntoView({ block: 'center' });
        linked.focus();
      }
    }
  }

  private body(view: View<readonly AgentRequest[]>, sending: ReadonlySet<string>, errors: ReadonlyMap<string, string>): void {
    if (view.kind === 'loading') {
      const bar = (cls: string): HTMLElement => h('span', { class: `skeleton-bar ${cls}`, 'aria-hidden': 'true' });
      this.stateSlot.replaceChildren(h('div', { role: 'status', 'aria-busy': 'true' }, h('p', { class: 'sr-only' }, 'Chargement des demandes…'), ...[0, 1].map(() => h('div', { class: 'skeleton-row', 'aria-hidden': 'true' }, bar('w-a'), bar('w-b')))));
      return;
    }
    if (view.kind === 'failed') {
      this.stateSlot.replaceChildren(problem('La liste des demandes', view.reason, () => void this.board.refresh()));
      return;
    }
    if (view.value.length === 0) {
      this.stateSlot.replaceChildren(h('div', { class: 'empty', role: 'status' }, h('p', { class: 'empty-title' }, 'Rien à traiter'), h('p', {}, "Aucun run n'attend de réponse. Une demande apparaît ici dès qu'un run en pose une, et vous recevez un lien par notification.")));
      return;
    }
    const focus = this.focusedId();
    const ordered = [...view.value].sort((a, b) => Number(b.id === focus) - Number(a.id === focus));
    const byItem = new Map<string, AgentRequest[]>();
    for (const r of ordered) {
      byItem.set(r.itemId, [...(byItem.get(r.itemId) ?? []), r]);
    }
    keyed(
      this.list,
      [...byItem],
      ([item]) => `item:${item}`,
      ([item]) => h('div', { class: 'item' }, h('h3', {}, `Item ${item}`), h('div')),
      (group, [, list]) =>
        keyed(group.lastElementChild!, list, (r) => r.id, (r) => this.card(r), (node, r) => this.update(node, r, sending.has(r.id), errors.get(r.id), r.id === focus)),
    );
    if (this.stateSlot.firstChild !== this.list) {
      this.stateSlot.replaceChildren(this.list);
    }
  }

  /** La demande à mettre en tête : l'attribut, à défaut le paramètre `request` de l'adresse. */
  private focusedId(): string | null {
    return this.getAttribute('request') ?? new URLSearchParams(location.search).get('request');
  }

  /** La carte d'une demande et son formulaire, construits une fois : `update` ne remplace aucun champ. */
  // ponytail: les options d'une demande ne changent pas après sa création, elles sont posées une fois.
  private card(r: AgentRequest): HTMLElement {
    const draft = this.draft(r.id);
    const field = r.options.length === 0 ? [] : [
      h(
        'fieldset',
        {},
        h('legend', {}, 'Votre choix'),
        ...r.options.map((o, i) => {
          const input = h('input', { type: 'radio', name: `choice-${r.id}`, value: o, id: `o-${r.id}-${i}`, 'data-key': `choice:${r.id}:${i}`, ...(draft.choice === o ? { checked: '' } : {}) });
          input.addEventListener('change', () => this.drafts.set(r.id, { ...this.draft(r.id), choice: o }));
          return h('div', { class: 'option' }, input, h('label', { for: `o-${r.id}-${i}` }, o, ...(o === r.recommended ? [h('span', { class: 'recommended' }, ' (recommandée)')] : [])));
        }),
      ),
    ];
    const text = h('input', { type: 'text', id: `t-${r.id}`, 'data-key': `text:${r.id}`, autocomplete: 'off', value: draft.text });
    text.addEventListener('input', () => this.drafts.set(r.id, { ...this.draft(r.id), text: text.value }));
    const form = h(
      'form',
      { novalidate: '' },
      ...field,
      h('label', { for: `t-${r.id}` }, r.options.length === 0 ? 'Votre réponse' : 'Ou une autre réponse'),
      text,
      h('p', { class: 'error', id: `e-${r.id}`, role: 'alert', hidden: '' }),
      h('div', { class: 'submit' }, button('Répondre', () => undefined, { type: 'submit', class: 'primary', 'data-key': `submit:${r.id}` })),
    );
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      void this.send(r);
    });
    const article = h('article', { class: 'pos-card request' }, h('p', { class: 'meta' }), h('p', { class: 'question' }), h('div', { class: 'review' }), h('p', { class: 'consequence' }), form);
    if (r.kind === 'decision' && r.options.join() === DECISION_OPTIONS) {
      void this.showReview(r, article);
    }
    return article;
  }

  /** Fills the card of a review decision waiting for you: its question, its option labels, and its blocking findings with the link to the change page. */
  private async showReview(r: AgentRequest, article: HTMLElement): Promise<void> {
    const decision = await waitingReview(r.itemId);
    if (decision === null) {
      return;
    }
    const question = REVIEW_DECISION(decision.change, decision.blockers.length);
    this.reviewQuestions.set(r.id, question);
    article.querySelector('.question')!.textContent = question;
    article.querySelector('.submit button')!.setAttribute('aria-label', `Répondre à : ${question}`);
    article.querySelectorAll('fieldset label').forEach((label, i) => (label.firstChild!.textContent = OPTION_LABEL[r.options[i]!]!));
    article.querySelector('.review')!.replaceChildren(
      h('ul', {}, ...decision.blockers.map((f) => h('li', {}, h('strong', {}, f.reviewer), ` ${f.scope} : ${f.finding}`))),
      h('a', { href: `change?item=${encodeURIComponent(r.itemId)}` }, 'Voir le change'),
    );
  }

  private update(article: Element, r: AgentRequest, sending: boolean, error: string | undefined, linked: boolean): void {
    article.classList.toggle('linked', linked);
    if (linked) {
      article.setAttribute('aria-current', 'true');
    } else {
      article.removeAttribute('aria-current');
    }
    article.querySelector('.meta')!.replaceChildren(h('span', { class: 'kind' }, KIND[r.kind]), h('span', {}, `Run ${r.runId}`), r.overdue ? h('span', { class: 'overdue' }, 'Délai dépassé') : h('span', {}, `À répondre avant ${r.deadline.toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })}`));
    const question = this.reviewQuestions.get(r.id) ?? r.question;
    article.querySelector('.question')!.textContent = question;
    article.querySelector('.consequence')!.textContent = NO_ANSWER[r.kind](r.recommended);
    const text = article.querySelector<HTMLInputElement>('input[type="text"]')!;
    const message = article.querySelector<HTMLElement>('.error')!;
    message.hidden = error === undefined;
    message.textContent = error ?? '';
    if (error === undefined) {
      text.removeAttribute('aria-invalid');
      text.removeAttribute('aria-describedby');
    } else {
      text.setAttribute('aria-invalid', 'true');
      text.setAttribute('aria-describedby', message.id);
    }
    const send = article.querySelector<HTMLButtonElement>('.submit button')!;
    send.textContent = sending ? 'Envoi…' : 'Répondre';
    send.disabled = sending;
    send.setAttribute('aria-label', `Répondre à : ${question}`);
  }

  private draft(id: string): { choice: string; text: string } {
    return this.drafts.get(id) ?? { choice: '', text: '' };
  }

  private async send(r: AgentRequest): Promise<void> {
    const { choice, text } = this.draft(r.id);
    const answer = text.trim() !== '' ? text.trim() : choice;
    if (answer === '') {
      this.pendingFocus = `text:${r.id}`;
      this.setError(r.id, ANSWER_REQUIRED);
      return;
    }
    this.setError(r.id, null);
    this.sending$.next(new Set([...this.sending$.value, r.id]));
    const outcome = await this.board.answer(r.id, answer);
    const left = new Set(this.sending$.value);
    left.delete(r.id);
    this.sending$.next(left);
    this.report(r, outcome);
  }

  private report(r: AgentRequest, outcome: AnswerOutcome): void {
    switch (outcome.kind) {
      case 'answered':
        this.drafts.delete(r.id);
        this.notify({ kind: 'ok', text: ANSWERED(r.question) });
        return;
      case 'answered-not-resumed':
        this.drafts.delete(r.id);
        this.notify({ kind: 'err', text: withRefusal(NOT_RESUMED, outcome.refusal), action: { label: 'Relancer la reprise', run: () => void this.resume(r.id) } });
        return;
      case 'already-answered':
        this.drafts.delete(r.id);
        this.notify({ kind: 'err', text: ALREADY_ANSWERED });
        return;
      case 'empty':
        this.pendingFocus = `text:${r.id}`;
        this.setError(r.id, ANSWER_REQUIRED);
        return;
      case 'failed':
        this.setError(r.id, failedAnswer(outcome.reason));
        return;
    }
  }

  private async resume(id: string): Promise<void> {
    const outcome = await this.board.resume(id);
    this.notify(outcome.kind === 'resumed' ? { kind: 'ok', text: RESUMED } : { kind: 'err', text: withRefusal(RESUME_FAILED, outcome.refusal), action: { label: 'Relancer la reprise', run: () => void this.resume(id) } });
  }

  private setError(id: string, message: string | null): void {
    const next = new Map(this.errors$.value);
    if (message === null) {
      next.delete(id);
    } else {
      next.set(id, message);
    }
    this.errors$.next(next);
  }

  private notice(notice: Notice): HTMLElement {
    return h('div', { class: `notice ${notice.kind}`, role: notice.kind === 'err' ? 'alert' : 'status' }, h('span', {}, notice.text), ...(notice.action === undefined ? [] : [button(notice.action.label, notice.action.run, { 'data-key': 'notice:action' })]));
  }

  /** Un message de succès disparaît seul ; un message d'erreur reste jusqu'à ce qu'il soit remplacé. */
  private notify(notice: Notice | null): void {
    clearTimeout(this.noticeTimer);
    this.notice$.next(notice);
    if (notice?.kind === 'ok') {
      this.noticeTimer = setTimeout(() => this.notice$.next(null), NOTICE_MS);
    }
  }
}

/** The options that the pack `flow-review` gives its decision, in its order. */
const DECISION_OPTIONS = ['proceed', 'revise', 'abandon'].join();

/** The change name and the blocking findings of a review waiting for a decision; null when the review is not waiting, the item has no change, or a read fails. */
async function waitingReview(itemId: string): Promise<{ change: string; blockers: ReviewFinding[] } | null> {
  const reads = reviewReads();
  try {
    const record = await firstValueFrom(reads.review(itemId));
    if (record.status !== 'waiting') {
      return null;
    }
    const { change } = await firstValueFrom(reads.item(itemId));
    return change === null ? null : { change, blockers: blockingFindings(record) };
  } catch {
    // ponytail: a 404, a 422, an unreachable server: the card stays as the pack wrote it, which still takes the answer.
    return null;
  }
}

function button(label: string, onClick: () => void, attrs: Record<string, string> = {}): HTMLButtonElement {
  const el = h('button', { type: 'button', ...attrs }, label);
  el.addEventListener('click', onClick);
  return el;
}
