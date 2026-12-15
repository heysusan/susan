import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { problemOf } from './http-requests-gateway';

/** Sends a request to the API: a network failure raises `GatewayUnreachableError`, an error status `GatewayRejectedError`. */
export async function send(fetcher: typeof fetch, url: string, init: RequestInit = {}): Promise<Response> {
  let response: Response;
  try {
    response = await fetcher(url, { ...init, headers: { Accept: 'application/json, application/problem+json', ...init.headers } });
  } catch (cause) {
    throw new GatewayUnreachableError({ cause });
  }
  if (!response.ok) {
    const problem = await problemOf(response);
    throw new GatewayRejectedError(response.status, problem.code, problem.refusal, problem.field === undefined ? undefined : { field: problem.field });
  }
  return response;
}
