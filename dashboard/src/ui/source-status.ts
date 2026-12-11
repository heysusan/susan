import type { Observable } from 'rxjs';
import type { SourceEntry } from '../domain/run';
import type { SourceView } from '../application/usecases';
import { BASE_STYLE, h, keyed } from './dom';
import { CONNECTION, formatTime, SOURCE_NAME, SOURCE_STATE } from './labels';
import { SOURCES_ICON } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { services } from './services';

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`${BASE_STYLE}
.pos-card[data-state="ok"] { border-color: var(--pos-line); }
.pos-card[data-state="alert"] { background: var(--pos-err-tint); }
.sources { list-style: none; margin: 0; padding: 0; }
.tile { display: none; width: var(--pos-icon-box-nav); height: var(--pos-icon-box-nav); }
.tile svg { width: 16px; height: 16px; }
.tile:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
/* compact form, in the sidebar rail: the tile only; the text stays in the DOM, so that role="status" keeps announcing it */
:host([compact]) { padding: 0 var(--pos-s3); }
:host([compact]) .tile { display: inline-flex; }
:host([compact]) .pos-card { padding: 0; border: 0; box-shadow: none; background: none; }
:host([compact]) .pos-card > :not(.tile) { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
`);

const GLYPH: Record<SourceEntry['state'], string> = { available: '✓', unavailable: '✕', disabled: '–' };

/** <nexus-source-status> : la carte des sources d'AWF et de la connexion temps réel (design.md, « La carte des sources »). */
export class SourceStatusElement extends ReactiveElement<SourceView> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  static readonly observedAttributes = ['compact'];

  /** One line on the state of the sources and of the realtime connection, for the tooltip of the compact form. */
  summary = 'Sources';

  private readonly tile = h('span', { class: 'tile pos-icon', role: 'img', 'aria-label': this.summary });

  private readonly list = h('ul', { class: 'sources' });
  private readonly sync = h('p', { class: 'sync' });
  private readonly realtime = h('p', { class: 'realtime' });
  private readonly card = h(
    'section',
    { class: 'pos-card', role: 'status' },
    this.tile,
    h('header', { class: 'pos-card-header' }, h('h2', {}, 'Sources')),
    this.list,
    this.sync,
    this.realtime,
  );

  protected override mount(): void {
    this.tile.innerHTML = SOURCES_ICON; // constant SVG, no external data
    this.root.append(this.card);
  }

  /** The tile is in the tab order only in the compact form, where it stands for the whole card. */
  attributeChangedCallback(): void {
    if (this.hasAttribute('compact')) this.tile.setAttribute('tabindex', '0');
    else this.tile.removeAttribute('tabindex');
  }

  protected state$(): Observable<SourceView> {
    return services().watchSource.execute();
  }

  protected render({ source, connection }: SourceView): void {
    const entries = source?.sources ?? [];
    keyed(
      this.list,
      entries,
      (e) => e.name,
      () => h('li'),
      (node, e) => {
        node.textContent = `${GLYPH[e.state]} ${SOURCE_NAME[e.name]} : ${SOURCE_STATE[e.state]}`;
      },
    );
    const down = entries.filter((e) => e.state === 'unavailable');
    const alert = source === null || source.state === 'unavailable' || down.length > 0;
    this.card.dataset.state = alert ? 'alert' : 'ok';
    if (alert) this.tile.dataset.tone = 'alert';
    else delete this.tile.dataset.tone;
    const sources =
      source === null
        ? 'état inconnu'
        : down.length > 0
          ? down.map((e) => `${SOURCE_NAME[e.name]} ${SOURCE_STATE.unavailable}`).join(', ')
          : source.state === 'unavailable'
            ? `AWF ${SOURCE_STATE.unavailable}`
            : 'toutes disponibles';
    this.summary = `Sources : ${sources} · temps réel ${CONNECTION[connection]}`;
    this.tile.setAttribute('aria-label', this.summary);
    this.sync.textContent =
      source === null
        ? "État inconnu : l'API du dashboard ne répond pas. Vérifiez que le serveur du tableau de bord tourne, puis rechargez la page."
        : source.lastSyncAt === null
          ? 'jamais synchronisée'
          : `Dernière synchronisation à ${formatTime(source.lastSyncAt)}`;
    this.realtime.textContent = `Temps réel : ${CONNECTION[connection]}`;
  }
}
