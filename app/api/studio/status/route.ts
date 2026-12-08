const DASHBOARD_BASE = 'http://127.0.0.1:8091';

// Jednostavan proxy na dashboardov /api/status - klijent ovo polla dok
// generira agenta preko pravog orchestratora, da zna radi li još
// (agent.running) i vidi live log (logTail), bez vremenskog ograničenja
// na strani Next.js rute.
export async function GET() {
  try {
    const res = await fetch(`${DASHBOARD_BASE}/api/status`, {
      cache: 'no-store',
      signal: AbortSignal.timeout(8000),
    });
    if (!res.ok) {
      return new Response(JSON.stringify({ error: `Dashboard vratio HTTP ${res.status}` }), {
        status: 502,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    const data = await res.json();
    return new Response(JSON.stringify(data), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e);
    return new Response(
      JSON.stringify({ error: 'Ne mogu dohvatiti status sa servera: ' + message }),
      { status: 502, headers: { 'Content-Type': 'application/json' } }
    );
  }
}
