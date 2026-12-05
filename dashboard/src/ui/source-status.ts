import type { Observable } from 'rxjs';
import type { SourceEntry } from '../domain/run';
import type { SourceView } from '../application/usecases';
import { BASE_STYLE, h, keyed } from './dom';
import { CONNECTION, formatTime, SOURCE_NAME, SOURCE_STATE } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { services } from './services';

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`${BASE_STYLE}
.pos-card[data-state="ok"] { border-color: var(--pos-line); }
.pos-card[data-state="alert"] { background: var(--pos-err-tint); }
.sources { list-style: none; margin: 0; padding: 0; }
`);

const GLYPH: Record<SourceEntry['state'], string> = { available: '✓', unavailable: '✕', disabled: '–' };

/** <nexus-source-status> : la carte des sources d'AWF et de la connexion temps réel (design.md, « La carte des sources »). */
export class SourceStatusElement extends ReactiveElement<SourceView> {
  static override sheets = [POSITRONIC_SHEET, SHEET];

  private readonly list = h('ul', { class: 'sources' });
  private readonly sync = h('p', { class: 'sync' });
  private readonly realtime = h('p', { class: 'realtime' });
  private readonly card = h(
    'section',
    { class: 'pos-card', role: 'status' },
    h('header', { class: 'pos-card-header' }, h('h2', {}, 'Sources')),
    this.list,
    this.sync,
    this.realtime,
  );

  protected override mount(): void {
    this.root.append(this.card);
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
    this.card.dataset.state = source === null || source.state === 'unavailable' || entries.some((e) => e.state === 'unavailable') ? 'alert' : 'ok';
    this.sync.textContent =
      source === null
        ? "État inconnu : l'API du dashboard ne répond pas. Vérifiez que le serveur du tableau de bord tourne, puis rechargez la page."
        : source.lastSyncAt === null
          ? 'jamais synchronisée'
          : `Dernière synchronisation à ${formatTime(source.lastSyncAt)}`;
    this.realtime.textContent = `Temps réel : ${CONNECTION[connection]}`;
  }
}
