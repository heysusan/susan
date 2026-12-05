import { map, type Observable, of } from 'rxjs';
import type { ClientFolder, ClientMilestoneView, ClientProfileView } from '../application/client';
import { forgeOwnerUrl } from '../domain/forge-links';
import { EMPTY_CLIENT, failedClient, NO_OWNER, PROGRESS_UNREAD, unknownClient, unlistedClient, unreadMilestones, type ClientMessage } from './client-messages';
import { SHEET } from './client-page-style';
import { clientProfile } from './client-services';
import { h, type Child } from './dom';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';

interface PageState {
  /** The owner the address names; null when it names none. */
  readonly owner: string | null;
  readonly profile: ClientProfileView;
}

const KIND: Record<'user' | 'organization', string> = { organization: 'Organisation', user: 'Compte personnel' };
const NUMBER = new Intl.NumberFormat('fr-FR');
const DUE = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', timeZone: 'UTC' });

const plural = (n: number, one: string, many: string): string => `${NUMBER.format(n)} ${n === 1 ? one : many}`;

/** The owner of `?owner=…`, trimmed; null when the address names none. */
const ownerOf = (search: string): string | null => {
  const owner = (new URLSearchParams(search).get('owner') ?? '').trim();
  return owner === '' ? null : owner;
};

/** The repositories of a milestone, without the owner every one of them shares. */
const repositoryNames = (repositories: readonly string[]): string => repositories.map((r) => r.slice(r.indexOf('/') + 1)).join(', ');

/**
 * <nexus-client-page>: the page of the client that `?owner=…` names. Its name, kind, repositories and open cards, its open
 * milestones with their progress, then its kanban: a <nexus-board-page client="…"> in lanes by repository.
 */
export class ClientPageElement extends ReactiveElement<PageState> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private owner: string | null = null;
  private readonly page = h('div', { class: 'page' });
  /** The kanban of the client, kept across renders so that its filters and its cards stay. */
  private board: HTMLElement | null = null;
  private shown = '';

  protected state$(): Observable<PageState> {
    const owner = this.owner;
    return owner === null ? of({ owner, profile: { kind: 'loading' } as const }) : clientProfile().state$().pipe(map((profile) => ({ owner, profile })));
  }

  override connectedCallback(): void {
    this.owner = ownerOf(window.location.search);
    super.connectedCallback();
    if (this.owner !== null) void clientProfile().load(this.owner);
  }

  protected override mount(): void {
    this.root.append(this.page);
  }

  protected render({ owner, profile }: PageState): void {
    const key = owner === null ? 'no-owner' : profile.kind === 'ready' ? `ready:${JSON.stringify(profile.value)}` : JSON.stringify(profile);
    if (key === this.shown) return;
    this.shown = key;
    if (owner === null) {
      this.page.replaceChildren(this.problem(NO_OWNER, this.clientsLink()));
      return;
    }
    switch (profile.kind) {
      case 'loading':
        this.page.replaceChildren(h('p', { role: 'status', 'aria-busy': 'true' }, `Chargement du client ${owner}…`));
        return;
      case 'unknown':
        this.page.replaceChildren(this.problem(unknownClient(owner), this.clientsLink()));
        return;
      case 'unlisted':
        this.page.replaceChildren(this.problem(unlistedClient(owner), this.retry(owner)));
        return;
      case 'failed':
        this.page.replaceChildren(this.problem(failedClient(owner, profile.reason), this.retry(owner)));
        return;
      case 'ready':
        this.page.replaceChildren(...this.folder(profile.value));
    }
  }

  private folder(client: ClientFolder): Node[] {
    const subtitle = [
      ...(client.kind === null ? [] : [KIND[client.kind]]),
      plural(client.repositoryCount, 'dépôt', 'dépôts'),
      plural(client.openCards, 'carte ouverte', 'cartes ouvertes'),
    ].join(' · ');
    const head = h(
      'header',
      { class: 'client-head' },
      h('div', {}, h('h2', { class: 'client-name' }, client.name), h('p', { class: 'subtitle' }, subtitle)),
      h('div', { class: 'head-actions' }, ...this.forgeLink(client.name), h('a', { href: 'backlog', class: 'pos-button primary' }, 'Nouvelle idée')),
    );
    const milestones = h(
      'section',
      { class: 'milestones-section', 'aria-labelledby': 'client-milestones' },
      h('h2', { class: 'section-title', id: 'client-milestones' }, 'Milestones'),
      h('div', { class: 'milestones' }, ...client.milestones.map((m) => this.milestone(m))),
    );
    milestones.hidden = client.milestones.length === 0;
    const notice = client.unreadMilestones.length === 0 ? [] : [h('p', { class: 'notice', role: 'status' }, unreadMilestones(client.unreadMilestones))];
    return [head, milestones, ...notice, client.openCards === 0 ? this.empty() : this.kanban(client.name)];
  }

  /** « Ouvrir dans Forgejo » to the page of the client on the forge; nothing when the server gives no address of the forge. */
  private forgeLink(owner: string): Node[] {
    const href = forgeOwnerUrl(owner, document.documentElement.dataset['forgeUrl'] ?? '');
    return href === null ? [] : [h('a', { href, class: 'pos-button', target: '_blank', rel: 'noopener' }, 'Ouvrir dans Forgejo')];
  }

  private milestone(m: ClientMilestoneView): HTMLElement {
    const due =
      m.dueOn === null
        ? h('p', { class: 'due' }, 'Sans échéance')
        : m.late
          ? h('p', { class: 'due late' }, h('span', { 'aria-hidden': 'true' }, '✕'), ` ${DUE.format(m.dueOn)}, en retard`)
          : h('p', { class: 'due' }, `Échéance ${DUE.format(m.dueOn)}`);
    return h(
      'article',
      { class: 'pos-card milestone-card' },
      h('h3', {}, m.title),
      due,
      ...this.progress(m),
      h('p', { class: 'repositories' }, repositoryNames(m.repositories)),
      h('p', { class: 'source' }, 'milestone Forgejo'),
    );
  }

  private progress(m: ClientMilestoneView): Node[] {
    const p = m.progress;
    if (p === null) return [h('p', { class: 'progress' }, PROGRESS_UNREAD)];
    if (p.total === 0) return [h('p', { class: 'progress' }, 'Aucune carte')];
    const label = `${plural(p.done, 'carte', 'cartes')} sur ${NUMBER.format(p.total)} ${p.done === 1 ? 'terminée' : 'terminées'}`;
    const fill = h('span', {});
    fill.style.width = `${Math.round((p.done / p.total) * 100)}%`;
    return [h('div', { class: 'bar', role: 'img', 'aria-label': label }, fill), h('p', { class: 'progress', 'aria-hidden': 'true' }, label)];
  }

  private kanban(name: string): HTMLElement {
    if (this.board?.getAttribute('client') !== name) {
      this.board = document.createElement('nexus-board-page');
      this.board.setAttribute('client', name);
    }
    return this.board;
  }

  private empty(): HTMLElement {
    return h(
      'div',
      { class: 'empty', role: 'status' },
      h('p', { class: 'empty-title' }, EMPTY_CLIENT.what),
      h('p', {}, EMPTY_CLIENT.detail),
    );
  }

  private problem(m: ClientMessage, action: Child): HTMLElement {
    return h('div', { class: 'problem', role: 'alert' }, h('p', {}, h('strong', {}, m.what)), h('p', {}, m.detail), action);
  }

  private clientsLink(): HTMLElement {
    return h('a', { href: 'clients', class: 'pos-button' }, 'Voir les clients');
  }

  private retry(owner: string): HTMLButtonElement {
    const button = h('button', { type: 'button', class: 'pos-button' }, 'Réessayer');
    button.addEventListener('click', () => void clientProfile().load(owner));
    return button;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'nexus-client-page': ClientPageElement;
  }
}
