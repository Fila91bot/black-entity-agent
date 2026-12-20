import { failure, readRun, runId } from '../run';

export async function GET(req: Request) {
  const id = runId(req);
  if (!id) return Response.json({ error: 'Nedostaje valjan run_id.' }, { status: 400 });
  try {
    return Response.json(await readRun('/api/status', id));
  } catch (e) {
    return failure(e);
  }
}
