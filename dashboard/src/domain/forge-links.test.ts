import { describe, expect, it } from 'vitest';
import { forgeOwnerUrl, pullRequestUrl } from './forge-links';

const FORGE = 'https://forgejo.example/';
describe('pullRequestUrl', () => {
  it('links a pull request of a repository on the forge', () => {
    expect(pullRequestUrl('gplanchat/witness', 12, FORGE)).toBe('https://forgejo.example/gplanchat/witness/pulls/12');
  });

  it('links nothing without repository, number or forge', () => {
    expect(pullRequestUrl(null, 12, FORGE)).toBeNull();
    expect(pullRequestUrl('gplanchat/witness', null, FORGE)).toBeNull();
    expect(pullRequestUrl('gplanchat/witness', 12, '')).toBeNull();
  });
});

describe('forgeOwnerUrl', () => {
  it('links the owner on the forge, or nothing without forge', () => {
    expect(forgeOwnerUrl('acme corp', FORGE)).toBe('https://forgejo.example/acme%20corp');
    expect(forgeOwnerUrl('acme', '')).toBeNull();
  });
});
