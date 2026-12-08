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

// ─── PRIVICI: tekst/kod datoteke pretvori u običan tekst ─────────────────────
// Model (OpenAI/OpenRouter provider) prima kao "file" samo slike i PDF.
// Preglednik .ts, .go, .sty... datotekama zna dati čudan MIME tip
// (npr. "text/x-texmacs.sty" ili "video/mp2t"), pa provider baci grešku
// "file part media type ... functionality not supported".
// Zato sve što nije slika ili PDF pročitamo kao tekst i pošaljemo kao tekst.
// Ovo se radi nad CIJELOM poviješću razgovora, pa i stara "loša" poruka
// više ne ruši svaki sljedeći odgovor.

function isNativelySupportedFile(mediaType?: string) {
  if (!mediaType) return false;
  return mediaType.startsWith('image/') || mediaType === 'application/pdf';
}

function decodeDataUrl(url: string): string | null {
  const match = url.match(/^data:([^,]*?),([\s\S]*)$/);
  if (!match) return null;
  const isBase64 = match[1].endsWith(';base64');
  try {
    return isBase64
      ? Buffer.from(match[2], 'base64').toString('utf-8')
      : decodeURIComponent(match[2]);
  } catch {
    return null;
  }
}

function looksLikeText(s: string) {
  // Ako ima puno "nevidljivih" znakova, to je binarna datoteka (zip, exe...).
  const sample = s.slice(0, 4000);
  const bad = sample.match(/[\u0000-\u0008\u000E-\u001F�]/g)?.length ?? 0;
  return bad < sample.length * 0.05;
}

const MAX_FILE_CHARS = 200_000;

function fileToTextPart(part: { url: string; filename?: string; mediaType?: string }) {
  const name = part.filename || 'datoteka';
  const content = decodeDataUrl(part.url);

  if (content === null || !looksLikeText(content)) {
    return {
      type: 'text' as const,
      text: `[Priložena datoteka "${name}" (${part.mediaType || 'nepoznat tip'}) nije tekstualna i model je ne može pročitati.]`,
    };
  }

  const trimmed =
    content.length > MAX_FILE_CHARS
      ? content.slice(0, MAX_FILE_CHARS) + '\n... [skraćeno, datoteka je prevelika]'
      : content;
  const ext = name.includes('.') ? name.split('.').pop() : '';

  return {
    type: 'text' as const,
    text: `Sadržaj priložene datoteke "${name}":\n\`\`\`${ext}\n${trimmed}\n\`\`\``,
  };
}

function sanitizeAttachments(messages: UIMessage[]): UIMessage[] {
  return messages.map((msg) => ({
    ...msg,
    parts: msg.parts.map((part) => {
      if (part.type === 'file' && !isNativelySupportedFile(part.mediaType)) {
        return fileToTextPart(part);
      }
      return part;
    }),
  })) as UIMessage[];
}

// ─── SYSTEM PROMPT ────────────────────────────────────────────────────────────

const DEFAULT_SYSTEM_PROMPT = `
Ti si specijalizirani tehnički AI asistent i orkestrator.
Daješ točne, sažete i strukturirane odgovore s fokusom na čistoću koda, performanse i pouzdanost.
Koristi dostupne alate kad god je to potrebno.
`;

// Dodaje se uvijek (i uz vlastiti system prompt), da model zna kad tražiti po webu.
function webSearchHint() {
  const danas = new Date().toISOString().slice(0, 10);
  return `
Današnji datum je ${danas}. Tvoje znanje ima datum prestanka i može biti zastarjelo.
Ako pitanje traži aktualne ili provjerljive činjenice (vijesti, cijene, verzije softvera,
dokumentaciju, događaje, ljude, "najnovije", "trenutno", "danas"), PRVO pozovi alat webSearch,
pa odgovori na temelju rezultata i na kraju navedi izvore (linkove).
Za opća pitanja, objašnjenja i pisanje koda koje ne ovise o svježim podacima, ne pretražuj.
Za vremensku prognozu koristi getWeather (jedan poziv po gradu vraća i prognozu za idućih dana).
Napravi najviše 2 web pretrage po pitanju, pa odgovori kratko iz onoga što si našao.
Za vijesti napravi SAMO JEDNU pretragu (topic: news) i izdvoji 3–5 najvažnijih, udarnih vijesti
(svaka: jedna rečenica + link). Ne nabrajaj sve i ne pretražuj dodatno.
Nikad ne zovi isti alat više puta s istim argumentima — iskoristi rezultat koji već imaš i odgovori.
`;
}

// ─── VRIJEME: WMO kod → opis na hrvatskom ───────────────────────────────────

function weatherCodeHr(code: number): string {
  const map: Record<number, string> = {
    0: 'vedro', 1: 'pretežno vedro', 2: 'djelomično oblačno', 3: 'oblačno',
    45: 'magla', 48: 'magla s injem',
    51: 'slaba rosulja', 53: 'rosulja', 55: 'jaka rosulja',
    56: 'ledena rosulja', 57: 'jaka ledena rosulja',
    61: 'slaba kiša', 63: 'kiša', 65: 'jaka kiša',
    66: 'ledena kiša', 67: 'jaka ledena kiša',
    71: 'slab snijeg', 73: 'snijeg', 75: 'jak snijeg', 77: 'zrnati snijeg',
    80: 'slabi pljuskovi', 81: 'pljuskovi', 82: 'jaki pljuskovi',
    85: 'snježni pljuskovi', 86: 'jaki snježni pljuskovi',
    95: 'grmljavina', 96: 'grmljavina s tučom', 99: 'jaka grmljavina s tučom',
  };
  return map[code] ?? `kod ${code}`;
}

// ─── WEB PRETRAGA (Tavily) ───────────────────────────────────────────────────
// Ako u .env.local postoji TAVILY_API_KEY, koristi se tvoj ključ (1000 besplatnih
// pretraga mjesečno). Bez ključa radi "keyless" način — besplatno, ali s nižim limitom.

async function tavilySearch(query: string, maxResults: number, topic: 'general' | 'news' = 'general') {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  if (process.env.TAVILY_API_KEY) {
    headers.Authorization = `Bearer ${process.env.TAVILY_API_KEY}`;
  } else {
    headers['X-Tavily-Access-Mode'] = 'keyless';
  }

  const res = await fetch('https://api.tavily.com/search', {
    method: 'POST',
    headers,
    body: JSON.stringify({
      query,
      max_results: maxResults,
      search_depth: 'basic',
      topic,
      include_answer: 'basic',
    }),
    signal: AbortSignal.timeout(20_000),
  });

  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(`Tavily HTTP ${res.status}: ${text.slice(0, 300)}`);
  }

  const data: {
    answer?: string;
    results?: { title: string; url: string; content: string }[];
  } = await res.json();

  return {
    sazetak: data.answer ?? null,
    rezultati: (data.results ?? []).map((r) => ({
      naslov: r.title,
      url: r.url,
      isjecak: r.content?.slice(0, 500),
    })),
  };
}

const MAX_STEPS = 6;

// Pretvara tehničke greške u jasnu poruku na hrvatskom (prikazuje se u chatu).
function friendlyError(error: unknown): string {
  const msg = error instanceof Error ? `${error.name}: ${error.message}` : String(error);
  if (/timeout|timed out|aborted/i.test(msg)) {
    return 'Model predugo ne odgovara (isteklo vrijeme čekanja). Besplatni modeli znaju biti preopterećeni — pokušaj ponovno ili odaberi drugi model.';
  }
  if (/429|rate.?limit/i.test(msg)) {
    return 'Previše zahtjeva prema modelu (429). Pričekaj minutu ili odaberi drugi model.';
  }
  if (/401|403|unauthori[sz]ed|api key/i.test(msg)) {
    return 'Problem s API ključem (401/403). Provjeri ključ u .env.local.';
  }
  return `Greška modela: ${msg.slice(0, 300)}`;
}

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
      // Kad klikneš Stop u chatu, server prestane raditi (prije je nastavljao minutama).
      abortSignal: req.signal,
      // Zaštita od vječnog čekanja: najviše 3 min ukupno, i najviše 90 s
      // bez ijednog novog dijela odgovora (besplatni modeli znaju zapeti).
      timeout: { totalMs: 180_000, chunkMs: 90_000 },
      model,
      system: (customSystemPrompt || DEFAULT_SYSTEM_PROMPT) + webSearchHint(),
      messages: await convertToModelMessages(sanitizeAttachments(messages)),
      // Najviše 6 koraka. U zadnjem koraku alati su isključeni, pa model MORA
      // napisati odgovor (prije je znao potrošiti sve korake na alate i ne odgovoriti).
      stopWhen: stepCountIs(MAX_STEPS),
      prepareStep: ({ stepNumber }) =>
        stepNumber >= MAX_STEPS - 1 ? { toolChoice: 'none' as const } : {},
      tools: {
        getWeather: tool({
          description:
            'Dohvaća stvarno trenutno vrijeme I prognozu za idućih nekoliko dana za GRAD (Open-Meteo, bez API ključa). ' +
            'Jedan poziv vraća sve (danas, sutra, prekosutra...) — ne zovi ga više puta za isti grad. ' +
            'Za prognozu radije koristi ovaj alat nego web pretragu.',
          inputSchema: z.object({
            location: z
              .string()
              .describe('Naziv GRADA (ne države), npr. Zagreb, Split, Rijeka, London, Berlin'),
            days: z
              .number()
              .int()
              .min(1)
              .max(7)
              .optional()
              .describe('Za koliko dana prognoza, uključujući danas (zadano 3)'),
          }),
          execute: async ({ location, days }) => {
            try {
              const geoRes = await fetch(
                `https://geocoding-api.open-meteo.com/v1/search?name=${encodeURIComponent(
                  location
                )}&count=5&language=hr&format=json`
              );
              if (!geoRes.ok) throw new Error('Geocoding nedostupan');
              const geoData: {
                results?: { latitude: number; longitude: number; name: string; country?: string; country_code?: string }[];
              } = await geoRes.json();

              if (!geoData.results || geoData.results.length === 0) {
                return { poruka: `Lokacija "${location}" nije pronađena. Upiši naziv grada.` };
              }

              // Ako ima više mjesta istog imena, prednost hrvatskom.
              const place = geoData.results.find((r) => r.country_code === 'HR') ?? geoData.results[0];
              const { latitude, longitude, name, country } = place;

              const weatherRes = await fetch(
                `https://api.open-meteo.com/v1/forecast?latitude=${latitude}&longitude=${longitude}` +
                  `&current=temperature_2m,relative_humidity_2m,weather_code,wind_speed_10m` +
                  `&daily=weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max,precipitation_sum,wind_speed_10m_max` +
                  `&timezone=auto&forecast_days=${days ?? 3}`
              );
              if (!weatherRes.ok) throw new Error('Vremenski servis nedostupan');
              const w = await weatherRes.json();

              const dani = (w.daily?.time ?? []).map((datum: string, i: number) => ({
                datum,
                opis: weatherCodeHr(w.daily.weather_code[i]),
                min: `${w.daily.temperature_2m_min[i]} °C`,
                max: `${w.daily.temperature_2m_max[i]} °C`,
                vjerojatnostOborina: `${w.daily.precipitation_probability_max[i] ?? 0} %`,
                kolicinaOborina: `${w.daily.precipitation_sum[i]} mm`,
                maxVjetar: `${w.daily.wind_speed_10m_max[i]} km/h`,
              }));

              return {
                lokacija: `${name}, ${country || ''}`,
                trenutno: {
                  opis: weatherCodeHr(w.current.weather_code),
                  temperatura: `${w.current.temperature_2m} °C`,
                  vlaznost: `${w.current.relative_humidity_2m} %`,
                  brzinaVjetra: `${w.current.wind_speed_10m} km/h`,
                  vrijemeAzuriranja: w.current.time,
                },
                prognoza: dani,
              };
            } catch {
              return {
                lokacija: location,
                napomena: 'Podatke uživo nije bilo moguće dohvatiti s vanjskog servisa.',
              };
            }
          },
        }),

        webSearch: tool({
          description:
            'Pretražuje internet i vraća svježe rezultate s linkovima. Koristi kad pitanje traži aktualne ili provjerljive činjenice (vijesti, cijene, verzije, dokumentacija, događaji).',
          inputSchema: z.object({
            query: z
              .string()
              .describe('Upit za pretragu, kratko i precizno (može na engleskom za tehničke teme)'),
            maxResults: z
              .number()
              .int()
              .min(1)
              .max(6)
              .optional()
              .describe('Koliko rezultata vratiti (zadano 4)'),
            topic: z
              .enum(['general', 'news'])
              .optional()
              .describe('"news" za vijesti i aktualne događaje, inače "general"'),
          }),
          execute: async ({ query, maxResults, topic }) => {
            try {
              return await tavilySearch(query, maxResults ?? 4, topic ?? 'general');
            } catch (err) {
              return {
                greska: `Pretraga nije uspjela: ${err instanceof Error ? err.message : String(err)}`,
                napomena: 'Odgovori iz vlastitog znanja i jasno reci korisniku da podaci možda nisu svježi.',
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

    return result.toUIMessageStreamResponse({
      sendReasoning: true,
      onError: (error) => friendlyError(error),
    });
  } catch (err: unknown) {
    const errorMessage = err instanceof Error ? err.message : String(err);
    return new Response(JSON.stringify({ error: errorMessage }), {
      status: 500,
      headers: { 'Content-Type': 'application/json' },
    });
  }
}
