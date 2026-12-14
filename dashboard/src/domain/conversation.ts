/**
 * One entry of the conversation of a run: a question the run asked or the answer it received.
 * `at` is `null` for a request recorded before the migration; `options` is empty on an answer and on a free question.
 */
export type ConversationEntry = {
  readonly kind: 'question' | 'answer';
  readonly request: string;
  readonly sequence: number;
  readonly text: string;
  readonly at: Date | null;
  readonly options: readonly string[];
};

export type ConversationAuthor = 'run' | 'you';

const kindRank = (e: ConversationEntry): number => (e.kind === 'question' ? 0 : 1);

/** Entries without a time come first, by sequence; the others follow by time. A question precedes its answer. */
const compare = (a: ConversationEntry, b: ConversationEntry): number => {
  if (a.at === null || b.at === null) {
    if (a.at !== b.at) return a.at === null ? -1 : 1;
    return a.sequence - b.sequence || kindRank(a) - kindRank(b);
  }
  return a.at.getTime() - b.at.getTime() || kindRank(a) - kindRank(b);
};

export function conversationOf(entries: readonly ConversationEntry[]): readonly ConversationEntry[] {
  return [...entries].sort(compare);
}

/** The questions with no answer entry of the same request. */
export function openQuestions(entries: readonly ConversationEntry[]): readonly ConversationEntry[] {
  const answered = new Set(entries.filter((e) => e.kind === 'answer').map((e) => e.request));
  return entries.filter((e) => e.kind === 'question' && !answered.has(e.request));
}

export function authorOf(entry: ConversationEntry): ConversationAuthor {
  return entry.kind === 'question' ? 'run' : 'you';
}
