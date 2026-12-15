import type { Subscription } from 'rxjs';
import type { FollowConversation } from '../application/conversation';
import type { AnswerOutcome } from '../application/requests';
import type { LoadFailure, View } from '../application/usecases';
import type { BacklogItem } from '../domain/backlog';
import { type ConversationEntry, openQuestions } from '../domain/conversation';
import { ANSWER_RECORDED, answerNotRecorded, answerRequired, conversationReadFailure, CORRECTIONS_REQUIRED, NO_OPEN_QUESTION, RESOLVE_HINT } from './board-messages';
import { revisionOf } from '../domain/board';
import { h } from './dom';
import { NOT_RESUMED, withRefusal } from './requests-messages';

let panelIds = 0;

export interface DiscussionHandlers {
  /** « Fermer », « Annuler » or Escape. */
  readonly close: () => void;
  /** The trimmed text of « Corrections à apporter »; empty only while the review of the change reads revise with Blockers. */
  readonly revise: (request: string) => void;
}

const reasonOf = (reason: LoadFailure): 'unreachable' | 'rejected' => (reason === 'unreachable' ? 'unreachable' : 'rejected');

/**
 * The discussion panel of a card: a modal dialog with the form « Corrections à apporter » (revision mode), or, given the
 * conversation of the last run, the field of its open question (answer mode).
 */
export class DiscussionPanel {
  readonly element: HTMLElement;
  private readonly id = `discussion-${++panelIds}`;
  private readonly heading: HTMLHeadingElement;
  private readonly body = h('div');
  /** The field that takes the focus when the panel opens; null until the answer mode shows one. */
  private input: HTMLElement | null = null;
  private subscription: Subscription | null = null;
  /** Answer mode: the question shown, the answers recorded from this panel, the content in place and whether it awaits the focus. */
  private shown: ConversationEntry | null = null;
  private readonly recorded = new Map<string, string>();
  private shownKey = '';
  private focusPending = false;
  private readonly notice = h('p', { role: 'status' });

  constructor(item: BacklogItem, handlers: DiscussionHandlers, follow: FollowConversation | null = null) {
    const { id } = this;
    const closeButton = h('button', { type: 'button', class: 'pos-chip' }, 'Fermer');
    this.heading = h('h2', { id: `${id}-title`, tabindex: '-1' }, item.title);
    this.element = h(
      'section',
      { class: 'discussion', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': `${id}-title` },
      h('div', { class: 'discussion-head' }, this.heading, closeButton),
      this.body,
    );
    closeButton.addEventListener('click', handlers.close);
    if (follow === null) {
      this.body.append(this.reviseForm(item, handlers));
    } else {
      this.body.append(this.notice, h('div'));
      this.subscription = follow.state$().subscribe((state) => this.show(state, follow));
      void follow.refresh();
    }
    this.element.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        handlers.close();
      } else if (e.key === 'Tab') {
        this.trap(e);
      }
    });
  }

  /** Moves the focus to the field of the panel, or to its heading while the answer mode has no field yet. */
  focus(): void {
    if (this.input === null) {
      this.focusPending = true;
      this.heading.focus();
    } else {
      this.input.focus();
    }
  }

  /** Stops following the conversation, once the panel leaves the page. */
  dispose(): void {
    this.subscription?.unsubscribe();
  }

  private reviseForm(item: BacklogItem, handlers: DiscussionHandlers): HTMLFormElement {
    const { id } = this;
    const blocking = item.progress?.known === true ? (item.progress.review?.blocking ?? 0) : 0;
    const optional = revisionOf(item.progress) === 'resolve';
    const hint = h('p', { class: 'hint', id: `${id}-hint` }, RESOLVE_HINT(blocking));
    const input = h('textarea', optional ? { id: `${id}-field`, rows: '3', 'aria-describedby': hint.id } : { id: `${id}-field`, rows: '3' });
    this.input = input;
    const error = h('p', { class: 'error', id: `${id}-error`, hidden: '' });
    const cancel = h('button', { type: 'button', class: 'pos-chip' }, 'Annuler');
    const form = h(
      'form',
      { novalidate: '' },
      h('div', {}, h('label', { for: input.id }, 'Corrections à apporter'), ...(optional ? [hint] : []), input, error),
      h('div', { class: 'offer' }, h('button', { type: 'submit', class: 'pos-button primary' }, 'Lancer la révision'), cancel),
    );
    cancel.addEventListener('click', handlers.close);
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      const request = input.value.trim();
      if (request === '' && !optional) {
        error.textContent = CORRECTIONS_REQUIRED;
        error.hidden = false;
        input.setAttribute('aria-invalid', 'true');
        input.setAttribute('aria-describedby', error.id);
        input.focus();
        return;
      }
      handlers.revise(request);
    });
    return form;
  }

  /** Replaces the content only when what it shows changes, so that the text typed in the field stays. */
  private show(state: View<readonly ConversationEntry[]>, follow: FollowConversation): void {
    let key: string;
    let content: () => Node;
    if (state.kind === 'loading') {
      key = 'loading';
      content = () => h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement de la question…');
    } else if (state.kind === 'failed') {
      key = 'failed';
      content = () => h('p', { class: 'error', role: 'alert' }, conversationReadFailure(reasonOf(state.reason)));
    } else {
      const open = openQuestions(state.value).find((q) => !this.recorded.has(q.request));
      if (open !== undefined) this.shown = open;
      const q = this.shown;
      const answer = q === null ? undefined
        : (state.value.find((e) => e.kind === 'answer' && e.request === q.request)?.text ?? this.recorded.get(q.request));
      if (open !== undefined) {
        key = `open:${open.request}`;
        content = () => this.answerForm(open, follow);
      } else if (q !== null && answer !== undefined) {
        key = `answered:${q.request}`;
        content = () => h('div', { class: 'answered' }, h('p', { class: 'question' }, q.text), h('p', { class: 'answer' }, answer));
      } else {
        key = 'none';
        content = () => h('p', { role: 'status' }, NO_OPEN_QUESTION);
      }
    }
    if (key === this.shownKey) return;
    this.shownKey = key;
    this.input = null;
    const node = content();
    this.body.lastElementChild?.replaceWith(node);
    if (this.focusPending && state.kind !== 'loading') {
      this.focusPending = false;
      ((node instanceof HTMLElement ? node.querySelector<HTMLElement>('input, textarea') : null) ?? this.heading).focus();
    }
  }

  /** One field for `q`: a radio group in a fieldset when it has options, a textarea otherwise. */
  private answerForm(q: ConversationEntry, follow: FollowConversation): HTMLFormElement {
    const id = `${this.id}-answer`;
    const error = h('p', { class: 'error', id: `${id}-error`, role: 'alert', hidden: '' });
    let field: HTMLElement;
    let value: () => string;
    if (q.options.length > 0) {
      const radios = q.options.map((o, i) => h('input', { type: 'radio', name: id, id: `${id}-${i}`, value: o }));
      field = h('fieldset', {}, h('legend', {}, q.text), ...radios.map((r, i) => h('div', {}, r, h('label', { for: r.id }, q.options[i]!))));
      this.input = radios[0]!;
      value = () => radios.find((r) => r.checked)?.value ?? '';
    } else {
      const textarea = h('textarea', { id, rows: '3' });
      field = h('div', {}, h('label', { for: id }, q.text), textarea);
      this.input = textarea;
      value = () => textarea.value;
    }
    const described = q.options.length > 0 ? field : this.input;
    const focusTarget = this.input;
    const fail = (message: string): void => {
      error.textContent = message;
      error.hidden = false;
      described.setAttribute('aria-invalid', 'true');
      described.setAttribute('aria-describedby', error.id);
      focusTarget.focus();
    };
    const form = h('form', { novalidate: '' }, field, error, h('div', { class: 'offer' }, h('button', { type: 'submit', class: 'pos-button primary' }, 'Envoyer la réponse')));
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      const answer = value().trim();
      if (answer === '') {
        fail(answerRequired(q.text));
        return;
      }
      void follow.answer(q.request, answer).then((outcome) => this.answered(q, answer, outcome, follow, fail));
    });
    return form;
  }

  private async answered(q: ConversationEntry, answer: string, outcome: AnswerOutcome, follow: FollowConversation, fail: (m: string) => void): Promise<void> {
    switch (outcome.kind) {
      case 'answered':
        this.notice.textContent = ANSWER_RECORDED;
        this.recorded.set(q.request, outcome.request.response ?? answer);
        break;
      case 'answered-not-resumed':
        this.notice.textContent = withRefusal(NOT_RESUMED, outcome.refusal);
        this.recorded.set(q.request, outcome.request.response ?? answer);
        break;
      case 'already-answered':
        break;
      case 'empty':
        fail(answerNotRecorded(q.text, 'rejected'));
        return;
      case 'failed':
        fail(answerNotRecorded(q.text, reasonOf(outcome.reason)));
        return;
    }
    await follow.refresh();
  }

  /** Tab from the last control goes to the first, Shift+Tab from the first goes to the last. */
  private trap(e: KeyboardEvent): void {
    const controls = [...this.element.querySelectorAll<HTMLElement>('button, textarea, input')].filter((c) => !(c as HTMLButtonElement).disabled);
    const first = controls[0];
    const last = controls[controls.length - 1];
    const active = (this.element.getRootNode() as ShadowRoot | Document).activeElement;
    const target = e.shiftKey ? (active === first ? last : undefined) : active === last ? first : undefined;
    if (target !== undefined) {
      e.preventDefault();
      target.focus();
    }
  }
}
