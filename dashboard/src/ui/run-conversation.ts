import { Observable, of } from 'rxjs';
import { type ConversationGateway, FollowConversation } from '../application/conversation';
import type { AnswerOutcome } from '../application/requests';
import type { View } from '../application/usecases';
import { authorOf, type ConversationEntry, conversationOf, openQuestions } from '../domain/conversation';
import { HttpConversationGateway } from '../infrastructure/http-conversation-gateway';
import { h } from './dom';
import { problem } from './problem';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { requestsBoard, requestsFeed } from './requests-services';
import { ALREADY_ANSWERED, ANSWER_REQUIRED, ANSWERED, failedAnswer, NOT_RESUMED } from './requests-messages';

let gateway: ConversationGateway | null = null;

/** Racine de composition de la conversation d'un run : les tests y injectent un double de la passerelle. */
export function configureConversation(g: ConversationGateway): void {
  gateway = g;
}

export function conversationGateway(): ConversationGateway {
  gateway ??= new HttpConversationGateway();
  return gateway;
}

type State = View<readonly ConversationEntry[]> | { readonly kind: 'idle' };

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`
.conversation { list-style: none; margin: 0; padding: 0; }
.conversation > li { padding: var(--pos-s2) 0; border-top: 1px solid var(--pos-line); }
.conversation > li:first-child { border-top: 0; }
.conversation .author { color: var(--pos-muted); font-size: var(--pos-fs-sm); }
.conversation .text { margin: var(--pos-s1) 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.conversation form { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); }
`);

const AUTHOR = { run: 'Le run', you: 'Vous' } as const;

function outcomeText(outcome: AnswerOutcome, question: string): string {
  switch (outcome.kind) {
    case 'answered': return ANSWERED(question);
    case 'answered-not-resumed': return NOT_RESUMED;
    case 'already-answered': return ALREADY_ANSWERED;
    case 'empty': return ANSWER_REQUIRED;
    case 'failed': return failedAnswer(outcome.reason);
  }
}

/**
 * <nexus-run-conversation run-id="…"> : les questions d'un run et leurs réponses, dans l'ordre. Une question ouverte porte
 * un bouton par option et un champ libre ; la réponse passe par le même chemin que la page « À traiter par vous ».
 */
export class RunConversationElement extends ReactiveElement<State> {
  static observedAttributes = ['run-id'];
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private follow: FollowConversation | null = null;
  /** Ce qui a été tapé, par demande : la relecture qui suit chaque changement ne l'efface pas. */
  private readonly drafts = new Map<string, string>();
  private readonly notice = h('p', { role: 'status' });
  private readonly body = h('div');

  attributeChangedCallback(): void {
    this.restart();
  }

  protected override mount(): void {
    this.root.append(this.notice, this.body);
  }

  protected state$(): Observable<State> {
    const id = this.getAttribute('run-id');
    if (id === null || id === '') return of<State>({ kind: 'idle' });
    const follow = new FollowConversation(id, conversationGateway(), requestsBoard());
    this.follow = follow;
    return new Observable<State>((subscriber) => {
      const subscription = follow.state$().subscribe(subscriber);
      subscription.add(follow.follow(requestsFeed()));
      // the upgrade subscribes twice (attribute, then connection): only the subscription still open reads
      queueMicrotask(() => {
        if (!subscription.closed) void follow.refresh();
      });
      return subscription;
    });
  }

  protected render(state: State): void {
    if (state.kind === 'idle') {
      this.body.replaceChildren();
    } else if (state.kind === 'loading') {
      this.body.replaceChildren(h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement de la conversation…'));
    } else if (state.kind === 'failed') {
      this.body.replaceChildren(problem('La conversation du run', state.reason, () => void this.follow?.refresh()));
    } else if (state.value.length === 0) {
      this.body.replaceChildren(h('p', { class: 'empty', role: 'status' }, 'Aucune question pour ce run.'));
    } else {
      const open = new Set(openQuestions(state.value));
      // ponytail: la liste est reconstruite à chaque relecture ; seul le texte tapé est gardé, par `drafts`
      this.body.replaceChildren(h('ol', { class: 'conversation', 'aria-label': 'Conversation du run' },
        ...conversationOf(state.value).map((e) => h('li', { 'data-author': authorOf(e) },
          h('span', { class: 'author' }, AUTHOR[authorOf(e)]),
          h('p', { class: 'text' }, e.text),
          ...(open.has(e) ? [this.form(e)] : [])))));
    }
  }

  private form(q: ConversationEntry): HTMLFormElement {
    const id = `t-${q.request}`;
    const text = h('input', { type: 'text', id, autocomplete: 'off', value: this.drafts.get(q.request) ?? '' });
    text.addEventListener('input', () => this.drafts.set(q.request, text.value));
    const choices = q.options.map((o) => {
      const b = h('button', { type: 'button' }, o);
      b.addEventListener('click', () => void this.send(q, o));
      return b;
    });
    const form = h('form', { novalidate: '' }, ...choices,
      h('label', { for: id }, q.options.length === 0 ? 'Votre réponse' : 'Ou une autre réponse'), text,
      h('button', { type: 'submit', class: 'primary' }, 'Répondre'));
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      void this.send(q, text.value);
    });
    return form;
  }

  private async send(q: ConversationEntry, answer: string): Promise<void> {
    const follow = this.follow;
    if (follow === null) return;
    const outcome = await follow.answer(q.request, answer);
    if (outcome.kind !== 'empty' && outcome.kind !== 'failed') this.drafts.delete(q.request);
    this.notice.textContent = outcomeText(outcome, q.text);
    await follow.refresh();
  }
}
