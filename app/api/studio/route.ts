import { APICallError, generateObject, generateText } from 'ai';
import { z } from 'zod';
import { isServerModel, isDirectStudioModel } from '@/lib/model-registry';
import { openaiClient, openrouterClient } from '@/lib/ai-clients';

// Server orchestrator zadaci znaju trajati i preko sat vremena (puna agentska
// petlja: pisanje koda, build, lint, popravci u krug) — zato ova ruta NIKAD
// ne čeka da zadatak završi. Samo ga pokrene na serveru i odmah vrati odgovor;
// klijent (page.tsx) dalje sam polla /api/studio/status i /api/studio/result.
export const maxDuration = 60;

const NEMOTRON_MODEL = 'nvidia/nemotron-3-ultra-550b-a55b:free';
const DASHBOARD_BASE = 'http://127.0.0.1:8091';

function resolveStudioModel(modelId?: string) {
  if (!modelId || isServerModel(modelId)) {
    return openrouterClient(NEMOTRON_MODEL);
  }
  if (modelId.includes('/')) {
    return openrouterClient(modelId);
  }
  return openaiClient(modelId);
}

async function fetchServerContext(): Promise<string> {
  try {
    const res = await fetch(`${DASHBOARD_BASE}/api/studio-context`, {
      signal: AbortSignal.timeout(5000),
    });
    if (!res.ok) return '';
    const data = await res.json();
    return data.context ?? '';
  } catch {
    return '';
  }
}

const agentSchema = z.object({
  agentName: z.string(),
  role: z.string(),
  tagline: z.string(),
  systemPrompt: z.string(),
  tools: z.array(
    z.object({
      name: z.string(),
      description: z.string(),
      zodSchemaCode: z.string(),
      implementationSnippet: z.string(),
    })
  ),
  samplePrompts: z.array(z.string()),
  fullCode: z.string(),
});

async function dashboardFetch(path: string, init?: RequestInit, timeoutMs = 10000) {
  return fetch(`${DASHBOARD_BASE}${path}`, {
    ...init,
    signal: AbortSignal.timeout(timeoutMs),
  });
}

// startOrchestratorTask samo POKREĆE zadatak na serveru i vraća se ODMAH —
// ne čeka da završi. Čekanje/polling radi klijent preko /api/studio/status.
// orchestratorModelFor: koji OpenRouter model server orchestrator treba
// koristiti. 'server:nemotron' (ili ništa) = zadani besplatni model na serveru
// (vraća undefined); 'server:anthropic/claude-sonnet-5.5' -> 'anthropic/claude-sonnet-5.5'.
function orchestratorModelFor(studioModel?: string): string | undefined {
  if (!studioModel || studioModel === 'server:nemotron') return undefined;
  return studioModel.slice('server:'.length);
}

async function startOrchestratorTask(goal: string, model?: string): Promise<string> {
  // Model ide na server kao oznaka u prvom retku cilja — orchestrator je
  // pročita i makne. Tako radi bez ikakve izmjene agent-dashboarda. Šaljemo ga
  // i kao zasebno polje "model", za slučaj da ga dashboard kasnije prosljeđuje.
  const fullGoal = model ? `[ORCH_MODEL: ${model}]\n${goal}` : goal;
  let res: Response;
  try {
    // A legacy dashboard could launch a job before reporting that it lacks run IDs.
    const check = await dashboardFetch('/api/status', { cache: 'no-store' });
    if (!check.ok || !Object.hasOwn(await check.json(), 'run_id')) {
      throw new Error('DASHBOARD_VERSION');
    }
    res = await dashboardFetch('/api/run', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(model ? { goal: fullGoal, model } : { goal: fullGoal }),
    });
  } catch (error) {
    if (error instanceof Error && error.message === 'DASHBOARD_VERSION') {
      throw new Error('Dashboard nije potvrdio podršku za run_id. Provjeri je li servis ažuriran. Zadatak nije pokrenut.');
    }
    throw new Error(
      'Ne mogu se spojiti na server. Provjeri je li SSH tunel otvoren (ssh -L 8091:localhost:8091 -N -f agent@2.29.208.74) i radi li agent-dashboard na serveru.'
    );
  }

  if (res.status === 409) {
    throw new Error('Agent na serveru je već zauzet drugim zadatkom — pričekaj da završi pa pokušaj ponovno.');
  }
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(`Server je odbio zadatak (HTTP ${res.status}): ${text}`);
  }
  const { run_id } = await res.json();
  if (typeof run_id !== 'string' || !/^[0-9a-f]{32}$/.test(run_id)) {
    throw new Error('Dashboard nije potvrdio ID zadatka. Provjeri status prije novog pokušaja.');
  }
  return run_id;
}

function buildGoal(prompt: string, specialization?: string): string {
  return `Napravi specijaliziranog agenta/program prema ovom zahtjevu, kao novi ili prošireni projekt unutar workspace/project:

ZAHTJEV:
${prompt}
${specialization ? `\nDODATNA SPECIJALIZACIJA:\n${specialization}` : ''}

Radi isključivo u mapi "project" unutar workspacea. Obavezno slijedi skill "radni-tok-prije-isporuke" u potpunosti: struktura projekta i README prije koda, provjeri preko search_web sve u što nisi 100% siguran, piši kod tek kad si siguran, i ne javljaj da je zadatak gotov dok sve relevantne provjere/testovi stvarno ne prođu.`;
}

export async function POST(req: Request) {
  try {
    const { prompt, specialization, studioModel } = await req.json();

    if (!prompt || typeof prompt !== 'string' || !prompt.trim()) {
      return new Response(JSON.stringify({ error: 'Opis agenta je obavezan' }), {
        status: 400,
        headers: { 'Content-Type': 'application/json' },
      });
    }

    if (!studioModel || isServerModel(studioModel)) {
      try {
        const run_id = await startOrchestratorTask(buildGoal(prompt, specialization), orchestratorModelFor(studioModel));
        return new Response(JSON.stringify({ mode: 'async', started: true, run_id }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      } catch (e) {
        const message = e instanceof Error ? e.message : String(e);
        console.error('[Studio Orchestrator Error]:', message);
        return new Response(JSON.stringify({ error: message }), {
          status: 502,
          headers: { 'Content-Type': 'application/json' },
        });
      }
    }

    if (isDirectStudioModel(studioModel)) {
      let result;
      try {
        result = await generateText({
          model: openrouterClient.chat(studioModel),
          prompt,
          maxRetries: 0,
          abortSignal: req.signal,
        });
      } catch (error) {
        if (!APICallError.isInstance(error)) throw error;
        const degraded = /DEGRADED function cannot be invoked/i.test(error.responseBody ?? '');
        const reason = degraded ? 'NVIDIA je označila uslugu kao DEGRADED.' : error.message;
        return Response.json({
          error: `Direktni Nemotron (HTTP ${error.statusCode ?? '?'}): ${reason}`,
          status: 'PROVIDER_ERROR',
        }, { status: 502 });
      }
      if (!result.text.trim()) {
        return Response.json({ error: 'Nemotron je vratio prazan odgovor (' + result.finishReason + ').' }, { status: 502 });
      }
      return Response.json({
        mode: 'sync',
        agent: {
          agentName: studioModel,
          role: 'Direct OpenRouter',
          tagline: 'Bez servera, skillova i provjere koda',
          systemPrompt: '',
          tools: [],
          samplePrompts: [],
          fullCode: result.text,
          source: 'direct',
        },
      });
    }

    const serverContext = await fetchServerContext();

    const systemInstruction = `
Ti si vodeći AI Arhitekt i Orkestrator.

Tvoj zadatak je generirati STROGO SPECIJALIZIRANOG AI Agenta za programere i specifične softverske zadatke.

Agent NE smije biti generički chatbot, nego specijalizirani stručnjak s točno definiranim opsegom, pravilima i alatima.

ZAHTJEV KORISNIKA:
${prompt}

${specialization ? `DODATNA SPECIJALIZACIJA:\n${specialization}` : ''}

UPUTE ZA GENERIRANJE:

1. agentName: Točan i upečatljiv naziv agenta.
2. role: Točna stručna uloga, npr. PostgreSQL Database Performance Engineer.
3. tagline: Jedna jasna rečenica koja definira svrhu agenta.
4. systemPrompt: Cijeli, detaljan, produkcijski System Prompt.
5. tools: Generiraj potrebne alate za specijalizaciju (name, description, zodSchemaCode, implementationSnippet). Ako agent ne treba vanjske alate, vrati prazan niz.
6. samplePrompts: Tri konkretna testna pitanja koja demonstriraju sposobnosti agenta.
7. fullCode: Kompletan TypeScript kod Next.js Route Handlera s Vercel AI SDK-om, spreman za kopiranje u projekt.

VAŽNA PRAVILA:
- Svi sadržaji moraju biti međusobno usklađeni.
- Nemoj generirati generičke ili nepotrebne alate.
- Nemoj izmišljati API ključeve, URL-ove ili vanjske servise.
- TypeScript kod mora biti smislen i tehnički ispravan.
${serverContext ? `\n\nDODATNI STANDARDI SA SERVERA (primijeni SAMO dijelove relevantne za jezik/stack koji korisnik traži):\n${serverContext}` : ''}
`;

    const model = resolveStudioModel(studioModel);

    let lastError: unknown;
    for (let attempt = 1; attempt <= 3; attempt++) {
      try {
        const result = await generateObject({
          model,
          schema: agentSchema,
          prompt: systemInstruction,
          abortSignal: AbortSignal.any([req.signal, AbortSignal.timeout(45_000)]),
        });
        return new Response(JSON.stringify({ mode: 'sync', agent: { ...result.object, source: 'sync' } }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      } catch (e) {
        lastError = e;
        if (req.signal.aborted) break;
        if (attempt < 3) await new Promise((r) => setTimeout(r, 1000 * attempt));
      }
    }
    throw lastError;
  } catch (err: unknown) {
    const errorMessage = err instanceof Error ? err.message : String(err);
    console.error('[Studio API Error]:', err);
    return new Response(JSON.stringify({ error: errorMessage }), {
      status: 500,
      headers: { 'Content-Type': 'application/json' },
    });
  }
}
