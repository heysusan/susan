import type { JournalEntry } from '../domain/journal';
import type { Run, RunUsage } from '../domain/run';
import { type Child, h, keyed } from './dom';
import { formatDuration, formatTime, questionHref, REQUEST_STATUS, STATUS } from './labels';

/** Styles du journal : une colonne d'heure en chasse fixe, un glyphe, le libellé ; le détail long est replié. */
export const JOURNAL_STYLE = `
.journal-title { margin: var(--pos-s6) 0 var(--pos-s2); font-size: var(--pos-fs-lg); font-weight: 600; }
.meta { margin: 0 0 var(--pos-s4); color: var(--pos-muted); font: 400 var(--pos-fs-sm) var(--pos-mono); }
.journal { list-style: none; margin: 0; padding: 0; color: var(--pos-ink); }
.journal > li { color: var(--pos-ink); display: grid; grid-template-columns: 9ch 2ch minmax(0, 1fr); gap: var(--pos-s2); padding: var(--pos-s2) 0; border-top: 1px solid var(--pos-line); }
.journal > li:first-child { border-top: 0; }
.journal .time { color: var(--pos-muted); font: 400 var(--pos-fs-sm)/1.75 var(--pos-mono); }
.journal .glyph { text-align: center; }
.journal .label { font-weight: 500; }
.journal .sub { color: var(--pos-muted); }
.journal .num { font-family: var(--pos-mono); font-size: var(--pos-fs-sm); }
.journal .bar { display: inline-block; vertical-align: middle; width: calc(var(--w) * 0.6); max-width: 60%; min-width: 2px; height: 4px; margin-left: var(--pos-s2);
                border-radius: 2px; background: var(--pos-accent); }
.journal details { margin-top: var(--pos-s1); color: var(--pos-muted); }
.journal summary { cursor: pointer; border-radius: 2px; }
.journal summary:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
.journal details ul { margin: var(--pos-s1) 0 0; padding-left: var(--pos-s4); }
.journal .answer { margin-top: var(--pos-s1); }
.journal .step-output { margin: var(--pos-s1) 0 0; padding: var(--pos-s2) var(--pos-s3); max-height: 24em; overflow: auto; border-radius: var(--pos-radius-control);
                         background: var(--pos-err-tint); color: var(--pos-ink); font: 400 var(--pos-fs-sm)/1.5 var(--pos-mono); white-space: pre-wrap; overflow-wrap: anywhere; }
.run-failure { margin-top: var(--pos-s1); padding: var(--pos-s2) var(--pos-s3); border-radius: var(--pos-radius-control); border-left: 3px solid var(--pos-err); background: var(--pos-err-tint); }
`;

const tokens = (n: number): string => n.toLocaleString('fr-FR');

function usageText(u: RunUsage): string {
  const detail = u.input === undefined ? '' : ` : ${tokens(u.input)} en entrée, ${tokens(u.output ?? 0)} en sortie, ${tokens(u.cache ?? 0)} lus en cache`;
  return `${tokens(u.total)} jetons${detail}`;
}

/** Une ligne du journal : heure (ou tiret), glyphe, puis le libellé et son détail. */
function row(entry: JournalEntry, css: string, glyph: string, ...body: Child[]): HTMLElement {
  return h(
    'li',
    { class: `entry-${entry.kind} ${css}`.trim(), 'data-kind': entry.kind },
    h('span', { class: 'time' }, entry.at === null ? '–' : formatTime(entry.at)),
    // le glyphe prend la couleur du statut ; le texte du statut suit dans la ligne, la couleur ne porte rien seule
    h('span', { class: `glyph ${css}`.trim(), 'aria-hidden': 'true' }, glyph),
    h('div', {}, ...body),
  );
}

const label = (text: string): HTMLElement => h('span', { class: 'label' }, text);
const sub = (text: string): HTMLElement => h('span', { class: 'sub' }, text);

function entryOf(entry: JournalEntry, run: Run, longest: number): HTMLElement {
  switch (entry.kind) {
    case 'started':
      return row(entry, '', '→', label('Run démarré'), sub(` · ${run.workflow}${run.project === null ? '' : `, projet ${run.project}`}`));
    case 'warnings': {
      const n = entry.warnings.length;
      return row(entry, 'stack-warnings', '!', h('details', {},
        h('summary', {}, label(`${n} ${n > 1 ? 'fonctionnalités' : 'fonctionnalité'} de la stack absentes du pod`)),
        h('ul', {}, ...entry.warnings.map((w) => h('li', {}, h('strong', {}, w.service), ` : ${w.feature}${w.detail === undefined ? '' : ` (${w.detail})`}. ${w.reason}`))),
      ));
    }
    case 'failure':
      return row(entry, 'status-failed', '✕', label("Échec avant le démarrage d'awf"),
        h('p', { class: 'run-failure', role: 'alert' }, `Le run a échoué avant le démarrage d'awf : ${entry.failure.message}`));
    case 'step': {
      const status = STATUS[entry.step.status];
      const duration: Child[] = entry.durationMs === null ? [] : [
        sub(' · '), h('span', { class: 'num' }, formatDuration(entry.durationMs)),
        // la barre donne l'échelle : sa longueur rapporte la durée à la plus longue étape du run
        h('span', { class: 'bar', 'aria-hidden': 'true', style: `--w: ${longest === 0 ? 0 : Math.round((entry.durationMs / longest) * 100)}%` }),
      ];
      // la sortie arrive telle que l'étape l'a écrite : du texte, jamais du balisage
      const output = entry.step.output === undefined || entry.step.output === '' ? [] : [
        h('details', { open: '' }, h('summary', {}, "Fin de la sortie de l'étape"), h('pre', { class: 'step-output' }, entry.step.output)),
      ];
      return row(entry, `status-${entry.step.status}`, status.glyph, label(entry.step.name), ' ', h('span', { class: `status-${entry.step.status}` }, status.label), ...duration, ...output);
    }
    case 'no-steps':
      return row(entry, '', '·', sub(entry.operator
        ? "L'opérateur n'a enregistré aucune étape pour ce run : il s'est arrêté avant sa première étape, ou il précède l'enregistrement des étapes. Le journal en montre le début, les questions et la fin."
        : "Aucune étape enregistrée pour l'instant."));
    case 'question': {
      const r = entry.request;
      const state = REQUEST_STATUS[r.state];
      const answer = r.state === 'answered'
        ? h('p', { class: 'answer' }, label(`Réponse : ${r.response ?? ''}`))
        : h('p', { class: 'answer' }, h('span', { class: 'status-waiting' }, `${state.glyph} ${state.label}`), ' · ', h('a', { class: 'link', href: questionHref(r) }, 'Répondre à la question'),
            sub(` · échéance ${r.deadline.toLocaleString('fr-FR')}`));
      const choices = [
        ...(r.options.length > 0 ? [`Options : ${r.options.join(', ')}`] : []),
        ...(r.recommended === null ? [] : [`recommandée : ${r.recommended}`]),
      ];
      return row(entry, '', '?', label(`Question : « ${r.question} »`), ...(choices.length === 0 ? [] : [h('p', { class: 'sub' }, choices.join(' · '))]), answer,
        h('details', {}, h('summary', {}, 'Détail de la question'), h('ul', {},
          ...(r.state === 'answered' ? [h('li', {}, `Échéance : ${r.deadline.toLocaleString('fr-FR')}`)] : []),
          h('li', {}, `Reprise à l'étape ${r.resumeStep}, réponse transmise dans reponse_${r.sequence}`))));
    }
    case 'lost':
      return row(entry, '', '!', label('Messages perdus'),
        sub(` · ${Object.entries(entry.lost).map(([emitter, n]) => `${emitter} : ${n}`).join(', ')}. Le journal peut être incomplet.`));
    case 'push':
      return pushEntry(entry);
    case 'finished': {
      const report = [
        ...(entry.exitCode === undefined ? [] : [`code de sortie ${entry.exitCode}`]),
        ...(entry.usage === undefined || entry.usage.total === 0 ? [] : [usageText(entry.usage)]),
      ];
      const tail = report.length === 0 ? [] : [sub(` · ${report.join(' · ')}`)];
      if (entry.suspended !== null) {
        // un run arrêté sur une question n'a pas échoué : il attend votre réponse, ou un autre run a repris avec elle
        const waiting = entry.suspended === 'open';
        return row(entry, waiting ? 'status-waiting' : 'status-answered', REQUEST_STATUS[entry.suspended].glyph,
          label(waiting ? 'Run arrêté, en attente de votre réponse' : 'Run arrêté sur sa question, réponse reçue'), ...tail);
      }
      const status = STATUS[entry.status];
      return row(entry, `status-${entry.status}`, status.glyph, label('Run terminé'), ' ', h('span', { class: `status-${entry.status}` }, status.label), ...tail);
    }
  }
}

const shortCommit = (commit: string | undefined): string => (commit === undefined ? '' : ` au commit ${commit.slice(0, 12)}`);

/** Ce que le run a fait de sa branche : poussée, laissée telle quelle et pourquoi, ou refusée par la forge. */
function pushEntry(entry: Extract<JournalEntry, { kind: 'push' }>): HTMLElement {
  const p = entry.push;
  const branch = p?.branch ?? '';
  if (entry.failure !== null) {
    const title = p?.status === 'rejected' ? `Push de ${branch} refusé par la forge` : `Push de ${branch} en échec`;
    return row(entry, 'status-failed', '✕', label(title),
      h('p', { class: 'run-failure', role: 'alert' }, entry.failure.message),
      ...(p?.message === undefined || p.message === '' ? [] : [h('details', {}, h('summary', {}, 'Sortie de git'), h('pre', { class: 'step-output' }, p.message))]));
  }
  switch (p?.status) {
    case 'pushed':
      return row(entry, 'status-completed', '↑', label(`Branche ${branch} poussée sur la forge`), sub(shortCommit(p.commit)));
    case 'unchanged':
      return row(entry, '', '·', label('Aucun push'), sub(` · la branche ${branch} n'a aucun commit que la forge n'a pas.`));
    case 'default_branch':
      return row(entry, '', '·', label('Aucun push'), sub(` · le run a fini sur la branche par défaut ${branch}, qu'un run ne pousse jamais. Ses commits sur ${branch} ne sont pas sur la forge.`));
    case 'detached':
      return row(entry, '', '·', label('Aucun push'), sub(' · le run a fini sur une tête détachée, sans branche à pousser.'));
    default:
      return row(entry, 'status-failed', '✕', label(`Push de ${branch} en échec`), sub(p?.message === undefined ? '' : ` · ${p.message}`));
  }
}

/** The sheet of the journal, built once and adopted by the elements that show it. */
export const JOURNAL_SHEET = new CSSStyleSheet();
JOURNAL_SHEET.replaceSync(JOURNAL_STYLE);

/** The key of each entry: its kind and its rank among the entries of that kind, stable while the run goes on. */
function keysOf(entries: readonly JournalEntry[]): string[] {
  const seen = new Map<string, number>();
  return entries.map((e) => {
    const n = seen.get(e.kind) ?? 0;
    seen.set(e.kind, n + 1);
    return `${e.kind}:${n}`;
  });
}

/** Fills the journal `ol` of a run, one line per entry: a kept line is updated in place, its folded details stay as they were. */
export function fillJournal(list: Element, run: Run, entries: readonly JournalEntry[]): void {
  const longest = Math.max(0, ...entries.map((e) => (e.kind === 'step' ? e.durationMs ?? 0 : 0)));
  const keys = keysOf(entries);
  const items = entries.map((entry, i) => ({ entry, key: keys[i] ?? '' }));
  keyed(list, items, (item) => item.key, (item) => entryOf(item.entry, run, longest), (node, { entry }) => {
    const fresh = entryOf(entry, run, longest);
    if (fresh.innerHTML === node.innerHTML && fresh.className === node.className) return;
    const open = [...node.querySelectorAll('details')].map((d) => d.open);
    node.className = fresh.className;
    node.replaceChildren(...fresh.childNodes);
    node.querySelectorAll('details').forEach((d, i) => { d.open = open[i] ?? d.open; });
  });
}

/** Le journal d'un run, une ligne par entrée. */
export function journalList(run: Run, entries: readonly JournalEntry[]): HTMLElement {
  const list = h('ol', { class: 'journal', 'aria-label': 'Journal du run' });
  fillJournal(list, run, entries);
  return list;
}
