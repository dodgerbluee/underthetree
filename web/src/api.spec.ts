import { beforeEach, expect, test, vi } from 'vitest';
import { RequestError, api, identify } from './api';

const answer = (status: number, body?: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status });
const outdated = () => answer(403, { code: 'csrf', error: 'This page is out of date.' });
const fetched = vi.fn<(path: string, init: RequestInit) => Promise<Response>>();
const sent = () => fetched.mock.calls.map(([path, init]) => [init.method, path, (init.headers as Record<string, string>)['X-CSRF-Token']]);

beforeEach(() => {
  fetched.mockReset();
  vi.stubGlobal('fetch', fetched);
  identify({ user: { id: 7 }, csrfToken: 'first' });
});

test('changes carry the token and reading does not', async () => {
  fetched.mockResolvedValueOnce(answer(200, [])).mockResolvedValueOnce(answer(204));
  await api('/groups');
  await api('/groups', 'POST', { name: 'Family' });
  expect(sent()).toEqual([['GET', '/api/groups', undefined], ['POST', '/api/groups', 'first']]);
});

test('a new token is fetched and the same change is sent again', async () => {
  fetched.mockResolvedValueOnce(outdated()).mockResolvedValueOnce(answer(200, { user: { id: 7 }, csrfToken: 'second' }))
    .mockResolvedValueOnce(answer(201, { id: 1 })).mockResolvedValueOnce(answer(204));
  expect(await api('/groups', 'POST', { name: 'Family' })).toEqual({ id: 1 });
  expect(fetched.mock.calls[2][1].body).toBe(fetched.mock.calls[0][1].body);
  await api('/auth/logout', 'POST');
  expect(sent().map(call => call[2])).toEqual(['first', undefined, 'second', 'second']);
});

test('a change is never sent as someone else', async () => {
  fetched.mockResolvedValueOnce(outdated()).mockResolvedValueOnce(answer(200, { user: { id: 8 }, csrfToken: 'theirs' }));
  await expect(api('/groups', 'POST', { name: 'Family' })).rejects.toThrow('Someone else signed in');
  expect(fetched).toHaveBeenCalledTimes(2);
});

test('an ended session is reported as one', async () => {
  fetched.mockResolvedValueOnce(outdated()).mockResolvedValueOnce(answer(200, { user: null, csrfToken: '' }));
  await expect(api('/groups', 'POST', {})).rejects.toMatchObject({ status: 401 });
});

test('it gives up when the new token is refused too', async () => {
  fetched.mockResolvedValueOnce(outdated()).mockResolvedValueOnce(answer(200, { user: { id: 7 }, csrfToken: 'second' })).mockResolvedValueOnce(outdated());
  await expect(api('/groups', 'POST', {})).rejects.toBeInstanceOf(RequestError);
  expect(fetched).toHaveBeenCalledTimes(3);
});

test('other refusals are not repeated', async () => {
  fetched.mockResolvedValueOnce(answer(403, { error: 'Administrator access required' }));
  await expect(api('/admin/users', 'POST', {})).rejects.toThrow('Administrator access required');
  expect(fetched).toHaveBeenCalledTimes(1);
});
