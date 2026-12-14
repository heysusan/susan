// Stroked 24x24 icons shared by the components. Constant, without external data; each is decorative (aria-hidden).
import { h } from '../dom';

/** Wraps the paths of an icon in a stroked 24x24 SVG that takes the color of the text. */
export const stroked = (paths: string): string =>
  `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${paths}</svg>`;

/** Dashboard: a grid of four tiles. */
export const DASHBOARD_ICON = stroked('<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>');
/** Workflow editor: three linked nodes. */
export const EDITOR_ICON = stroked('<circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="12" r="2.5"/><circle cx="6" cy="18" r="2.5"/><path d="M8.2 7.1l7.6 3.8M8.2 16.9l7.6-3.8"/>');
/** Requests: an inbox tray. */
export const REQUESTS_ICON = stroked('<path d="M4 13h4l2 3h4l2-3h4M4 13l2-8h12l2 8v6H4z"/>');
/** Backlog: a bulleted list. */
export const BACKLOG_ICON = stroked('<path d="M9 6h11M9 12h11M9 18h11M4 6h.01M4 12h.01M4 18h.01"/>');
/** Board: a frame split in three columns. */
export const BOARD_ICON = stroked('<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16M15 4v16"/>');
/** Clients: a building. */
export const CLIENTS_ICON = stroked('<path d="M3 21h18M5 21V4h10v17M15 9h4v12M8 8h4M8 12h4M8 16h4"/>');
/** Costs: a euro sign. */
export const COSTS_ICON = stroked('<path d="M16 8a5 5 0 1 0 0 8M6 10.5h7M6 13.5h7"/>');
/** Servers: two stacked server units. */
export const SERVERS_ICON = stroked('<rect x="3" y="4" width="18" height="7" rx="1.5"/><rect x="3" y="13" width="18" height="7" rx="1.5"/><path d="M7 7.5h.01M7 16.5h.01"/>');
/** Sources: a database cylinder. */
export const SOURCES_ICON = stroked('<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>');

/** The icon then the label of a button or a tab: the icon is decorative, the label names the control and can change alone. */
export function iconLabel(svg: string, label: string): [HTMLElement, HTMLElement] {
  const icon = h('span', { class: 'pos-btn-icon', 'aria-hidden': 'true' });
  icon.innerHTML = svg; // constant SVG of this module, no external data
  return [icon, h('span', { class: 'pos-label' }, label)];
}

// Actions: one drawing per action, wherever the action appears.
/** Draft a change: a pencil. */
export const DRAFT_ICON = stroked('<path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>');
/** Have it reviewed: an eye. */
export const REVIEW_ICON = stroked('<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/>');
/** Accept: a check in a circle. */
export const ACCEPT_ICON = stroked('<circle cx="12" cy="12" r="9"/><path d="M8 12l3 3 5-6"/>');
/** Address the review notes: a speech bubble. */
export const REVISE_ICON = stroked('<path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z"/>');
/** Launch, apply every task: a play triangle. */
export const LAUNCH_ICON = stroked('<path d="M8 5v14l11-7z"/>');
/** Update the specifications: two circling arrows. */
export const SYNC_ICON = stroked('<path d="M20 11a8 8 0 0 0-14.9-3M4 4v4h4M4 13a8 8 0 0 0 14.9 3M20 20v-4h-4"/>');
/** Archive: a box with its lid. */
export const ARCHIVE_ICON = stroked('<rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v10h14V9M10 13h4"/>');
/** Mark ready: a check. */
export const READY_ICON = stroked('<path d="M5 12l5 5L19 7"/>');
/** Open the pull request: two branches merging. */
export const PULL_REQUEST_ICON = stroked('<circle cx="6" cy="6" r="2"/><circle cx="6" cy="18" r="2"/><circle cx="18" cy="18" r="2"/><path d="M6 8v8M18 16V9a3 3 0 0 0-3-3h-4M13 4l-2 2 2 2"/>');
/** Commit: a commit on its line. */
export const COMMIT_ICON = stroked('<circle cx="12" cy="12" r="3"/><path d="M3 12h6M15 12h6"/>');
/** Assign a project: a folder with a plus. */
export const ASSIGN_ICON = stroked('<path d="M3 6h6l2 2h10v11H3zM12 11v5M9.5 13.5h5"/>');
/** Cancel, a step back: a cross. */
export const CANCEL_ICON = stroked('<path d="M6 6l12 12M18 6L6 18"/>');
/** Close an idea: a cross in a circle. */
export const CLOSE_ICON = stroked('<circle cx="12" cy="12" r="9"/><path d="M9 9l6 6M15 9l-6 6"/>');
/** Keep, undo the closing: an arrow turning back. */
export const KEEP_ICON = stroked('<path d="M9 14L4 9l5-5M4 9h10a6 6 0 0 1 0 12h-3"/>');
/** Delete, remove: a bin. */
export const DELETE_ICON = stroked('<path d="M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3"/>');

// Tabs.
/** Properties: three sliders. */
export const PROPERTIES_ICON = stroked('<path d="M4 6h16M4 12h16M4 18h16"/><circle cx="9" cy="6" r="2"/><circle cx="15" cy="12" r="2"/><circle cx="8" cy="18" r="2"/>');
/** Source text (YAML): angle brackets. */
export const CODE_ICON = stroked('<path d="M8 7l-5 5 5 5M16 7l5 5-5 5"/>');
/** Flamegraph: stacked bars, narrower upwards. */
export const FLAMEGRAPH_ICON = stroked('<path d="M3 19h18M5 14h14M8 9h8M10 4h4"/>');
/** Sequence diagram: two lifelines and their messages. */
export const SEQUENCE_ICON = stroked('<path d="M6 3v18M18 3v18M6 8h12M15 5l3 3-3 3M18 15H6M9 12l-3 3 3 3"/>');
/** Conversation: two speech bubbles. */
export const CONVERSATION_ICON = stroked('<path d="M4 5h11v8H9l-4 3v-3H4z"/><path d="M15 9h5v8h-1v3l-4-3h-4v-4"/>');
/** Journal: a page of lines. */
export const JOURNAL_ICON = stroked('<path d="M6 3h9l3 3v15H6z"/><path d="M9 10h6M9 14h6M9 18h4"/>');
