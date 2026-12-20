export const dashboard = 'http://127.0.0.1:8091';

export function runId(req: Request) {
  const id = new URL(req.url).searchParams.get('run_id');
  return id && /^[0-9a-f]{32}$/.test(id) ? id : null;
}

export class RunError extends Error {
  constructor(message: string, public status: number) { super(message); }
}

export async function readRun(path: string, id: string) {
  const res = await fetch(dashboard + path + '?run_id=' + id, {
    cache: 'no-store', signal: AbortSignal.timeout(15000),
  });
  if (res.status === 409 || (res.ok && res.headers.get('x-run-id') !== id)) {
    throw new RunError('Zadatak je zamijenjen ili rezultat još nije spreman.', 409);
  }
  if (!res.ok) throw new RunError('Dashboard HTTP ' + res.status, 502);
  return res.json();
}

export function failure(e: unknown) {
  return Response.json({ error: e instanceof Error ? e.message : 'Greška dashboarda.' },
    { status: e instanceof RunError ? e.status : 502 });
}
