import { authorOf, conversationOf, openQuestions, type ConversationEntry } from './conversation';

const t = (s: number) => new Date(Date.UTC(2026, 10, 26, 9, 0, s));
const question = (request: string, sequence: number, at: Date | null, over: Partial<ConversationEntry> = {}): ConversationEntry => ({
  kind: 'question', request, sequence, text: `Question ${request}`, at, options: ['A', 'B'], ...over,
});
const answer = (request: string, sequence: number, at: Date | null, over: Partial<ConversationEntry> = {}): ConversationEntry => ({
  kind: 'answer', request, sequence, text: 'A', at, options: [], ...over,
});
const keys = (entries: readonly ConversationEntry[]) => entries.map((e) => `${e.kind}:${e.request}`);

describe('conversationOf', () => {
  it('orders the entries by time', () => {
    const entries = conversationOf([answer('r1/b', 2, t(40)), question('r1/a', 1, t(10)), question('r1/b', 2, t(30)), answer('r1/a', 1, t(20))]);
    expect(keys(entries)).toEqual(['question:r1/a', 'answer:r1/a', 'question:r1/b', 'answer:r1/b']);
  });

  it('orders the older requests without a time by sequence, each question before its answer, before the requests with a time', () => {
    const entries = conversationOf([question('r1/c', 3, t(10)), answer('r1/b', 2, null), question('r1/b', 2, null), answer('r1/a', 1, null), question('r1/a', 1, null)]);
    expect(keys(entries)).toEqual(['question:r1/a', 'answer:r1/a', 'question:r1/b', 'answer:r1/b', 'question:r1/c']);
    expect(entries.slice(0, 4).every((e) => e.at === null)).toBe(true);
  });

  it('places the question of a request before its answer recorded at the same time', () => {
    expect(keys(conversationOf([answer('r1/a', 1, t(10)), question('r1/a', 1, t(10))]))).toEqual(['question:r1/a', 'answer:r1/a']);
  });

  it('keeps the text and the options of the question and the text of the answer of one request', () => {
    const entries = conversationOf([answer('r1/a', 1, t(20), { text: 'B' }), question('r1/a', 1, t(10), { text: 'Quelle option choisir ?' })]);
    expect(entries).toMatchObject([
      { kind: 'question', request: 'r1/a', text: 'Quelle option choisir ?', options: ['A', 'B'], at: t(10) },
      { kind: 'answer', request: 'r1/a', text: 'B', at: t(20) },
    ]);
  });

  it('returns no entry for a run that asked nothing', () => {
    expect(conversationOf([])).toEqual([]);
  });
});

describe('openQuestions', () => {
  it('holds a question while the conversation has no answer entry of the same request', () => {
    const open = openQuestions([question('r1/a', 1, t(10)), answer('r1/a', 1, t(20)), question('r1/b', 2, t(30))]);
    expect(keys(open)).toEqual(['question:r1/b']);
  });

  it('closes the question once its answer entry arrives', () => {
    const asked = [question('r1/a', 1, t(10))];
    expect(keys(openQuestions(asked))).toEqual(['question:r1/a']);
    expect(openQuestions([...asked, answer('r1/a', 1, t(20))])).toEqual([]);
  });

  it('does not close a question with the answer of another request', () => {
    expect(keys(openQuestions([question('r1/b', 2, t(30)), answer('r1/a', 1, t(20))]))).toEqual(['question:r1/b']);
  });
});

describe('authorOf', () => {
  it('gives the question to the run', () => {
    expect(authorOf(question('r1/a', 1, t(10)))).toBe('run');
  });

  it('gives the answer to you', () => {
    expect(authorOf(answer('r1/a', 1, t(20)))).toBe('you');
  });
});
