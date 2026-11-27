
import { createOpenAI } from '@ai-sdk/openai';
import { generateObject } from 'ai';
import { z } from 'zod';
import { isServerModel } from '@/lib/model-registry';

const NEMOTRON_MODEL = 'nvidia/nemotron-3-ultra-550b-a55b:free';

const openrouterClient = createOpenAI({
  baseURL: 'https://openrouter.ai/api/v1',
  apiKey: process.env.OPENROUTER_API_KEY,
  headers: {
    'HTTP-Referer': 'http://localhost:3000',
    'X-Title': 'AI Agent Studio',
  },
});

const openaiClient = createOpenAI({
  apiKey: process.env.OPENAI_API_KEY,
});

function resolveStudioModel(modelId?: string) {
  if (!modelId || isServerModel(modelId)) {
    return openrouterClient(NEMOTRON_MODEL);
  }

  if (modelId.includes('/')) {
    return openrouterClient(modelId);
  }

  return openaiClient(modelId);
}

// Struktura izlaza koju Studio očekuje.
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

export async function POST(req: Request) {
  try {
    const { prompt, specialization, studioModel } = await req.json();

    if (!prompt || typeof prompt !== 'string' || !prompt.trim()) {
      return new Response(
        JSON.stringify({ error: 'Opis agenta je obavezan' }),
        {
          status: 400,
          headers: { 'Content-Type': 'application/json' },
        }
      );
    }

    const systemInstruction = `
Ti si vodeći AI Arhitekt i Orkestrator.

Tvoj zadatak je generirati STROGO SPECIJALIZIRANOG AI Agenta za programere i specifične softverske zadatke.

Agent NE smije biti generički chatbot, nego specijalizirani stručnjak s točno definiranim opsegom, pravilima i alatima.

ZAHTJEV KORISNIKA:
${prompt}

${specialization ? `DODATNA SPECIJALIZACIJA:\n${specialization}` : ''}

UPUTE ZA GENERIRANJE:

1. agentName:
   Točan i upečatljiv naziv agenta.

2. role:
   Točna stručna uloga, npr. PostgreSQL Database Performance Engineer.

3. tagline:
   Jedna jasna rečenica koja definira svrhu agenta.

4. systemPrompt:
   Cijeli, detaljan, produkcijski System Prompt.
   Mora definirati stručnu ulogu, opseg rada, pravila, ograničenja,
   zabranjene radnje i kriterije prihvaćanja rezultata.

5. tools:
   Generiraj potrebne alate za specijalizaciju.
   Svaki alat mora imati:
   - name: naziv u camelCase formatu
   - description: opis funkcionalnosti
   - zodSchemaCode: valjan TypeScript kod koji definira Zod shemu
   - implementationSnippet: implementaciju alata u TypeScriptu

   Ako agent ne treba vanjske alate, vrati prazan niz.

6. samplePrompts:
   Tri konkretna testna pitanja koja demonstriraju sposobnosti agenta.

7. fullCode:
   Kompletan TypeScript kod Next.js Route Handlera s Vercel AI SDK-om,
   spreman za kopiranje u projekt.
   Kod mora odgovarati generiranom agentu, njegovom System Promptu
   i definiranim alatima.

VAŽNA PRAVILA:
- Svi sadržaji moraju biti međusobno usklađeni.
- Nemoj generirati generičke ili nepotrebne alate.
- Nemoj izmišljati API ključeve, URL-ove ili vanjske servise.
- TypeScript kod mora biti smislen i tehnički ispravan.
- Vrati sadržaj koji odgovara svim poljima zadane strukture.
`;

    const model = resolveStudioModel(studioModel);

    let lastError: unknown;
    for (let attempt = 1; attempt <= 3; attempt++) {
      try {
        const result = await generateObject({
          model,
          schema: agentSchema,
          prompt: systemInstruction,
        });
        return new Response(JSON.stringify(result.object), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      } catch (e) {
        lastError = e;
        if (attempt < 3) await new Promise((r) => setTimeout(r, 1000 * attempt));
      }
    }
    throw lastError;

  } catch (err: unknown) {
    const errorMessage =
      err instanceof Error ? err.message : String(err);

    console.error('[Studio API Error]:', err);

    return new Response(
      JSON.stringify({
        error: errorMessage,
      }),
      {
        status: 500,
        headers: {
          'Content-Type': 'application/json',
        },
      }
    );
  }
}
