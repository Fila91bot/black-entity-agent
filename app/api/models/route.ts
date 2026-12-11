/**
 * GET /api/models
 * Dinamički dohvaća OpenRouter model katalog i mergira sa statičkim registrom.
 * Vraća objedinjeni katalog s metapodacima (tier, context, capabilities).
 */

import { STATIC_MODEL_REGISTRY, ModelDefinition, Capability } from '@/lib/model-registry';
import { NextResponse } from 'next/server';

interface OpenRouterModelData {
  id: string;
  name: string;
  context_length?: number;
  pricing?: {
    prompt: string;
    completion: string;
  };
  architecture?: {
    modality?: string;
  };
  top_provider?: {
    max_completion_tokens?: number;
  };
}

function inferCapabilities(model: OpenRouterModelData): Capability[] {
  const caps: Capability[] = ['chat'];
  const id = model.id.toLowerCase();
  const name = (model.name ?? '').toLowerCase();

  if (id.includes('coder') || id.includes('code') || name.includes('code') || id.includes('deepseek') || id.includes('qwen') || id.includes('starcoder'))
    caps.push('code');

  if (id.includes(':thinking') || id.includes('r1') || id.includes('o1') || id.includes('o3') || id.includes('reasoning') || name.includes('reasoning'))
    caps.push('reasoning');

  if (model.architecture?.modality?.includes('image') || id.includes('vision') || id.includes('vl') || id.includes('gemini') || id.includes('gpt-4o') || id.includes('claude-3'))
    caps.push('vision');

  // Tools: većina modernih modela podržava function calling
  if (!id.includes(':free') || id.includes('nemotron') || id.includes('llama') || id.includes('gemini') || id.includes('claude') || id.includes('gpt'))
    caps.push('tools');

  if ((model.context_length ?? 0) >= 128000)
    caps.push('long-context');

  if (id.includes('flash') || id.includes('mini') || id.includes('haiku') || id.includes('fast') || id.includes('turbo'))
    caps.push('fast');

  return [...new Set(caps)];
}

export async function GET() {
  try {
    // Pokušaj dohvatiti OpenRouter katalog
    const headers: Record<string, string> = {
      'HTTP-Referer': 'http://localhost:3000',
      'X-Title': 'AI Gateway',
    };
    if (process.env.OPENROUTER_API_KEY) {
      headers.Authorization = `Bearer ${process.env.OPENROUTER_API_KEY}`;
    }

    const orRes = await fetch('https://openrouter.ai/api/v1/models', {
      headers,
      next: { revalidate: 300 }, // cache 5 minuta
    });

    let dynamicModels: ModelDefinition[] = [];

    if (orRes.ok) {
          const orData: { data: OpenRouterModelData[] } = await orRes.json();
    
          dynamicModels = orData.data
        .filter((m) => {
          // Zadržavamo samo korisne modele — filtriramo embeddings itd.
          const id = m.id.toLowerCase();
          return !id.includes('embed') && !id.includes('whisper') && !id.includes('tts') && !id.includes('dall-e');
        })
        .map((m): ModelDefinition => {
          const contextK = Math.round((m.context_length ?? 4096) / 1000);
          const promptPrice = parseFloat(m.pricing?.prompt ?? '0');
          const isFree = promptPrice === 0 || m.id.endsWith(':free');

          // Provjeri postoji li već u statičkom registru
          const existing = STATIC_MODEL_REGISTRY.find((s) => s.id === m.id);

          return {
            id: m.id,
            name: existing?.name ?? m.name ?? m.id,
            provider: 'openrouter',
            tier: isFree ? 'free' : 'paid',
            contextK: existing?.contextK ?? contextK,
            capabilities: existing?.capabilities ?? inferCapabilities(m),
            badge: existing?.badge ?? (isFree ? 'Besplatno' : undefined),
            description: existing?.description,
            usedIn: existing?.usedIn ?? ['chat'],
            enabled: true,
          };
        });
    }

    // Mergaj: statički registar (lokalni + openai) + dinamički OpenRouter
    const staticNonOR = STATIC_MODEL_REGISTRY.filter(
      (m) => m.provider !== 'openrouter'
    );
    
    // Statičke OpenRouter zapise koristimo SAMO ako dinamički fetch nije uspio uopće.
    // Ako je uspio, a neki model nije u svježem popisu, znači da je OpenRouter
    // ukinuo/promijenio taj model — ne smijemo ga prikazivati sa starom "besplatno" oznakom.
    const staticOROnly = orRes.ok
      ? []
      : STATIC_MODEL_REGISTRY.filter((m) => m.provider === 'openrouter');
    
    const merged = [...staticNonOR, ...staticOROnly, ...dynamicModels];
    
    return NextResponse.json({ models: merged, source: orRes.ok ? 'dynamic' : 'static' });
  } catch {
    // Fallback na statički registar
    return NextResponse.json({ models: STATIC_MODEL_REGISTRY, source: 'static' });
  }
}
