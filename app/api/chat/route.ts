import { createOpenAI } from '@ai-sdk/openai';
import {
  streamText,
  UIMessage,
  convertToModelMessages,
  tool,
  stepCountIs,
} from 'ai';
import { z } from 'zod';

// ─── PROVIDER KLIJENTI ────────────────────────────────────────────────────────

const openaiClient = createOpenAI({
  apiKey: process.env.OPENAI_API_KEY,
});

const openrouterClient = createOpenAI({
  baseURL: 'https://openrouter.ai/api/v1',
  apiKey: process.env.OPENROUTER_API_KEY,
  headers: {
    'HTTP-Referer': 'http://localhost:3000',
    'X-Title': 'AI Gateway',
  },
});

// ─── MODEL RESOLVER ───────────────────────────────────────────────────────────
// Chat ne koristi server:nemotron — taj model je isključivo za Studio.

function resolveModel(modelId?: string) {
  if (!modelId) {
    if (process.env.OPENROUTER_API_KEY) {
      return openrouterClient('nvidia/nemotron-3-ultra-550b-a55b:free');
    }
    return openaiClient('gpt-4o-mini');
  }

  // OpenRouter — prefixed ili slash-separated
  if (modelId.startsWith('openrouter:')) {
    return openrouterClient(modelId.replace('openrouter:', ''));
  }
  if (modelId.includes('/')) {
    return openrouterClient(modelId);
  }

  // OpenAI direktni model
  return openaiClient(modelId);
}

// ─── SYSTEM PROMPT ────────────────────────────────────────────────────────────

const DEFAULT_SYSTEM_PROMPT = `
Ti si specijalizirani tehnički AI asistent i orkestrator.
Daješ točne, sažete i strukturirane odgovore s fokusom na čistoću koda, performanse i pouzdanost.
Koristi dostupne alate kad god je to potrebno.
`;

// ─── ROUTE HANDLER ────────────────────────────────────────────────────────────

export async function POST(req: Request) {
  try {
    const {
      messages,
      selectedModel,
      customSystemPrompt,
    }: {
      messages: UIMessage[];
      selectedModel?: string;
      customSystemPrompt?: string;
    } = await req.json();

    if (!Array.isArray(messages)) {
      return new Response(JSON.stringify({ error: 'Invalid messages array' }), {
        status: 400,
        headers: { 'Content-Type': 'application/json' },
      });
    }

    const model = resolveModel(selectedModel);

    const result = streamText({
      model,
      system: customSystemPrompt || DEFAULT_SYSTEM_PROMPT,
      messages: await convertToModelMessages(messages),
      stopWhen: stepCountIs(5),
      tools: {
        getWeather: tool({
          description:
            'Dohvaća stvarnu trenutnu vremensku prognozu za bilo koji grad (besplatni Open-Meteo servis, bez API ključa).',
          inputSchema: z.object({
            location: z
              .string()
              .describe('Naziv grada ili lokacije, npr. Zagreb, Split, Rijeka, London, Berlin'),
          }),
          execute: async ({ location }) => {
            try {
              const geoRes = await fetch(
                `https://geocoding-api.open-meteo.com/v1/search?name=${encodeURIComponent(
                  location
                )}&count=1&language=hr&format=json`
              );
              if (!geoRes.ok) throw new Error('Geocoding nedostupan');
              const geoData = await geoRes.json();

              if (!geoData.results || geoData.results.length === 0) {
                return { poruka: `Lokacija "${location}" nije pronađena na karti.` };
              }

              const { latitude, longitude, name, country } = geoData.results[0];
              const weatherRes = await fetch(
                `https://api.open-meteo.com/v1/forecast?latitude=${latitude}&longitude=${longitude}&current=temperature_2m,relative_humidity_2m,weather_code,wind_speed_10m`
              );
              if (!weatherRes.ok) throw new Error('Vremenski servis nedostupan');
              const weatherData = await weatherRes.json();

              return {
                lokacija: `${name}, ${country || ''}`,
                temperatura: `${weatherData.current.temperature_2m} °C`,
                vlaznost: `${weatherData.current.relative_humidity_2m} %`,
                brzinaVjetra: `${weatherData.current.wind_speed_10m} km/h`,
                vrijemeAzuriranja: weatherData.current.time,
              };
            } catch {
              return {
                lokacija: location,
                napomena: 'Podatke uživo nije bilo moguće dohvatiti s vanjskog servisa.',
              };
            }
          },
        }),

        calculate: tool({
          description: 'Sigurno izračunava matematičke operacije, formule i postotke.',
          inputSchema: z.object({
            expression: z
              .string()
              .describe('Matematički izraz, npr. "45 * 12 + 150"'),
          }),
          execute: async ({ expression }) => {
            try {
              const sanitized = expression.replace(/[^0-9+\-*/().^% e]/g, '');
              // eslint-disable-next-line no-new-func
              const rez = Function(`"use strict"; return (${sanitized})`)();
              return { izraz: expression, rezultat: rez };
            } catch {
              return { greska: `Neispravan izraz: ${expression}` };
            }
          },
        }),

        getCurrentTime: tool({
          description: 'Dohvaća točan datum, dan u tjednu, vrijeme i vremensku zonu.',
          inputSchema: z.object({
            timezone: z
              .string()
              .optional()
              .describe('IANA vremenska zona, npr. "Europe/Zagreb", "UTC"'),
          }),
          execute: async ({ timezone }) => {
            const tz = timezone || 'Europe/Zagreb';
            try {
              const now = new Date();
              return {
                vremenskaZona: tz,
                formatirano: new Intl.DateTimeFormat('hr-HR', {
                  timeZone: tz,
                  dateStyle: 'full',
                  timeStyle: 'long',
                }).format(now),
                iso: now.toISOString(),
              };
            } catch {
              const now = new Date();
              return { vremenskaZona: 'UTC', formatirano: now.toUTCString() };
            }
          },
        }),
      },
    });

    return result.toUIMessageStreamResponse();
  } catch (err: unknown) {
    const errorMessage = err instanceof Error ? err.message : String(err);
    return new Response(JSON.stringify({ error: errorMessage }), {
      status: 500,
      headers: { 'Content-Type': 'application/json' },
    });
  }
}
