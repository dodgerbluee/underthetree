export class RequestError extends Error {
  constructor(message: string, readonly status: number) { super(message); }
}

interface Identity { user: { id: number } | null; csrfToken: string }

// Kept in memory only, so another site's page can never send it.
let token = '';
let owner: number | undefined;

/** Remembers who this page belongs to, and the token that its changes carry. */
export function identify(session: Identity) {
  token = session.csrfToken;
  owner = session.user?.id;
}

/** The token changes when the same person signs in again in another tab. Another person's is not taken over. */
async function renewToken() {
  const response = await send('/auth/session', 'GET');
  if (!response.ok) throw await failure(response);
  const session: Identity = await response.json();
  if (!session.user) throw new RequestError('Sign in to continue', 401);
  if (session.user.id !== owner) throw new RequestError('Someone else signed in with this browser. Reload the page to continue.', 403);
  token = session.csrfToken;
}

function send(path: string, method: string, data?: unknown) {
  const headers: Record<string, string> = {};
  if (method !== 'GET') headers['X-CSRF-Token'] = token;
  if (data !== undefined && !(data instanceof Blob)) headers['Content-Type'] = 'application/json';
  return fetch('/api' + path, { method, headers, body: data === undefined || data instanceof Blob ? data : JSON.stringify(data) })
    .catch(() => { throw new Error('Could not reach the server. Check your connection and try again.'); });
}

async function failure(response: Response) {
  const body = await response.json().catch(() => ({}));
  return Object.assign(new RequestError(body.error || 'The request could not be completed.', response.status), { code: body.code as string | undefined });
}

export async function api<T>(path: string, method = 'GET', data?: unknown): Promise<T> {
  let response = await send(path, method, data);
  let error = response.ok ? undefined : await failure(response);
  if (error?.code === 'csrf' && owner !== undefined) {
    // Nothing was changed yet, so the same request can go again.
    await renewToken();
    response = await send(path, method, data);
    error = response.ok ? undefined : await failure(response);
  }
  if (error) throw error;
  return response.status === 204 ? undefined as T : response.json();
}
