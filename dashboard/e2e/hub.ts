// Publication sur le hub Mercure du Caddy de bout en bout, partagée par les fichiers e2e.
import { createHmac } from 'node:crypto';

/** Publie comme le fait le plan de contrôle : jeton HS256 « at+jwt » avec l'autorisation de publier sur `topic`. */
export async function publish(base: string, secret: string, topic: string, data: unknown): Promise<void> {
  const b64 = (v: unknown): string => Buffer.from(JSON.stringify(v)).toString('base64url');
  const hub = `${base}/.well-known/mercure`;
  const head = b64({ alg: 'HS256', typ: 'at+jwt' });
  const claims = b64({
    iss: 'https://localhost', aud: hub, exp: Math.floor(Date.now() / 1000) + 300,
    authorization_details: [{ type: 'https://mercure.rocks/authorization-detail', actions: ['publish'], topics: [{ match: topic, match_type: 'exact' }] }],
  });
  const signature = createHmac('sha256', secret).update(`${head}.${claims}`).digest('base64url');
  const response = await fetch(hub, {
    method: 'POST',
    headers: { Authorization: `Bearer ${head}.${claims}.${signature}`, 'Content-Type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams({ topic, data: JSON.stringify(data) }),
  });
  expect(response.status, 'the hub accepts the publication').toBeLessThan(300);
}
