/**
 * Dynamic Model Registry
 * - Odvaja Studio i Chat modele
 * - Podržava besplatne i plaćene modele
 * - Prikazuje kontekstni kapacitet i sposobnosti
 * - Nemotron na serveru (black-entity-agent) isključivo za Studio
 */

export type Provider =
  | 'openrouter'
  | 'openai'
  | 'server';   // SSH tunel → black-entity-agent (port 8000)

export type Capability =
  | 'chat'
  | 'code'
  | 'reasoning'
  | 'vision'
  | 'tools'
  | 'long-context'
  | 'fast';

export type ModelTier = 'free' | 'paid';

export interface ModelDefinition {
  id: string;             // ID koji se šalje API-ju
  name: string;           // Prikazni naziv
  provider: Provider;
  tier: ModelTier;
  contextK: number;       // Kontekstni kapacitet u K tokena
  capabilities: Capability[];
  badge?: string;         // Kratki badge tekst
  description?: string;
  /** Za koji tab je model namijenjen */
  usedIn: Array<'chat' | 'studio'>;
  /** Da li je model trenutno aktivan/dostupan */
  enabled: boolean;
}

// ─── STATIČKI KATALOG ────────────────────────────────────────────────────────
// OpenRouter modeli se dinamički dohvaćaju i mergaju sa statičkim registrom.
// Nemotron na serveru dostupan isključivo u Studio tabu.

export const STATIC_MODEL_REGISTRY: ModelDefinition[] = [
  // ── SERVER NEMOTRON (samo Studio) ───────────────────────────────────────────
  // Pokreće se na black-entity-agent (2.29.208.74) — SSH tunel port 8000.
  // Jedini model koji ima pristup direktno serveru; NE pojavljuje se u Chatu.
  {
    id: 'server:nemotron',
    name: 'NVIDIA Nemotron (Server)',
    provider: 'server',
    tier: 'free',
    contextK: 1000,
    capabilities: ['code', 'reasoning', 'tools'],
    badge: '🖥️ black-entity-agent',
    description: 'Nemotron model direktno na serveru black-entity-agent (SSH tunel :8000) — arhitekt i orkestrator za generiranje agenata',
    usedIn: ['studio'],   // ← SAMO STUDIO, ne Chat
    enabled: true,
  },

  // ── SERVER + PLAĆENI CLAUDE MODELI (samo Studio) ─────────────────────────────
  // Isti server orchestrator i ista pravila/provjere/skillovi kao Nemotron —
  // mijenja se samo model koji piše kod. Plaća se preko OpenRouter kredita.
  // ID nakon "server:" je OpenRouter ID; mora biti i u allowedModels u main.go.
  {
    id: 'server:anthropic/claude-sonnet-5.5',
    name: 'Claude Sonnet 5.5 (Server)',
    provider: 'server',
    tier: 'paid',
    contextK: 1000,
    capabilities: ['code', 'reasoning', 'tools', 'long-context'],
    badge: '🖥️ Preporučeno · plaćeno',
    description: 'Claude Sonnet 5.5 na server orchestratoru — najbolji omjer cijene i kvalitete za pisanje koda ($2 / $10 po milijun tokena)',
    usedIn: ['studio'],
    enabled: true,
  },
  {
    id: 'server:anthropic/claude-opus-5.5',
    name: 'Claude Opus 5.5 (Server)',
    provider: 'server',
    tier: 'paid',
    contextK: 1000,
    capabilities: ['code', 'reasoning', 'tools', 'long-context'],
    badge: '🖥️ Najjači · plaćeno',
    description: 'Claude Opus 5.5 na server orchestratoru — za najzahtjevnije zadatke, oko 2× skuplji od Sonnet 5.5 ($4 / $20 po milijun tokena)',
    usedIn: ['studio'],
    enabled: true,
  },

  {
    id: 'server:deepseek/deepseek-v4.1-flash-1017',
    name: 'DeepSeek V4.1 Flash (Server)',
    provider: 'server', tier: 'paid', contextK: 1000,
    capabilities: ['code', 'tools', 'fast'], badge: 'Hybrid',
    usedIn: ['studio'], enabled: true,
  },
  {
    id: 'server:deepseek/deepseek-v4.1-flash-1214',
    name: 'DeepSeek V4.1 Flash 1214 (Server)',
    provider: 'server', tier: 'paid', contextK: 1000,
    capabilities: ['code', 'tools', 'fast'], badge: 'Hybrid',
    usedIn: ['studio'], enabled: true,
  },
  {
    id: 'server:z-ai/glm-5.3:free',
    name: 'GLM 5.3 Free (Server)',
    provider: 'server', tier: 'free', contextK: 1048,
    capabilities: ['code', 'tools', 'reasoning', 'long-context'], badge: 'Free',
    description: 'OpenRouter · GLM 5.3 za glavni zadatak i workere bez promjene modela',
    usedIn: ['studio'], enabled: true,
  },
  {
    id: 'server:meta/muse-glimmer-1.5',
    name: 'Meta Muse Glimmer 1.5 30B (Server)',
    provider: 'server', tier: 'paid', contextK: 1048,
    capabilities: ['code', 'tools', 'reasoning', 'long-context'], badge: 'Hybrid',
    description: 'OpenRouter · glavni agent Muse Glimmer 1.5, pomoćnik DeepSeek 1017 po potrebi',
    usedIn: ['studio'], enabled: true,
  },
  // Direct Studio comparison — no server orchestration.
  {
    id: 'recursive/flint-v1.1:free',
    name: 'Recursive Flint v1.1',
    provider: 'openrouter',
    tier: 'free',
    contextK: 262,
    capabilities: ['chat', 'code'],
    badge: 'Free',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'nvidia/nemotron-3.5-lightning:free',
    name: 'NVIDIA Nemotron 3.5 Lightning',
    provider: 'openrouter',
    tier: 'free',
    contextK: 1000,
    capabilities: ['chat', 'code'],
    badge: 'Free',
    usedIn: ['chat'],
    enabled: true,
  },

  {
    id: 'google/gemma-4-26b-a4b-it:free',
    name: 'Gemma 4 26B A4B',
    provider: 'openrouter',
    tier: 'free',
    contextK: 262,
    capabilities: ['chat', 'code', 'tools'],
    badge: 'Free',
    description: 'Google Gemma 4 26B A4B — otvoreni model, besplatna varijanta na OpenRouteru',
    usedIn: ['chat'],
    enabled: true,
  },

  {
    id: 'deepseek/deepseek-v4.1-flash-1017',
    name: 'DeepSeek V4.1 Flash',
    provider: 'openrouter',
    tier: 'paid',
    contextK: 1000,
    capabilities: ['chat', 'code', 'fast', 'long-context'],
    badge: 'Paid',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'deepseek/deepseek-v4.1-flash-1214',
    name: 'DeepSeek V4.1 Flash 1214',
    provider: 'openrouter',
    tier: 'paid',
    contextK: 1000,
    capabilities: ['chat', 'code', 'fast', 'long-context'],
    badge: 'Paid',
    usedIn: ['chat'],
    enabled: true,
  },

  // ── OPENROUTER FREE ─────────────────────────────────────────────────────────
  {
    id: 'nvidia/nemotron-3-ultra-550b-a55b:free',
    name: 'NVIDIA Nemotron 3 Ultra (550B)',
    provider: 'openrouter',
    tier: 'free',
    contextK: 1000,
    capabilities: ['chat', 'code', 'reasoning', 'tools'],
    badge: '100% Besplatno',
    description: 'NVIDIA flagship model — orkestracija, arhitektura i kod',
    usedIn: ['chat', 'studio'],
    enabled: true,
  },
  {
    id: 'google/gemini-2.0-flash-exp:free',
    name: 'Gemini 2.0 Flash',
    provider: 'openrouter',
    tier: 'free',
    contextK: 1000,
    capabilities: ['chat', 'code', 'vision', 'tools', 'long-context', 'fast'],
    badge: '100% Besplatno',
    description: 'Google Gemini brzi model s ogromnim kontekstom',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'meta-llama/llama-3.3-70b-instruct:free',
    name: 'Llama 3.3 70B',
    provider: 'openrouter',
    tier: 'free',
    contextK: 128,
    capabilities: ['chat', 'code', 'tools'],
    badge: '100% Besplatno',
    description: 'Meta open-source flagship — jak za kod i analizu',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'deepseek/deepseek-r1:free',
    name: 'DeepSeek R1',
    provider: 'openrouter',
    tier: 'free',
    contextK: 64,
    capabilities: ['chat', 'reasoning', 'code'],
    badge: '100% Besplatno • Razmišljanje',
    description: 'DeepSeek R1 reasoning model — CoT razmišljanje',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'qwen/qwen3-235b-a22b:free',
    name: 'Qwen3 235B',
    provider: 'openrouter',
    tier: 'free',
    contextK: 128,
    capabilities: ['chat', 'code', 'reasoning', 'tools'],
    badge: '100% Besplatno',
    description: 'Alibaba Qwen3 — MoE arhitektura, 235B ukupno',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    // POTVRĐENO uživo preko /api/v1/models (26.11.2026): pravi ID ima ':free' sufiks.
    // pricing: {prompt:'0', completion:'0'}, context_length: 262144, reasoning.mandatory: true
    id: 'recursive/flint-v1.0:free',
    name: 'Recursive Flint v1.0',
    provider: 'openrouter',
    tier: 'free',
    contextK: 256,
    capabilities: ['chat', 'code', 'reasoning', 'tools', 'long-context'],
    badge: '100% Besplatno • Razmišljanje',
    description: 'Recursive Flint v1.0 — MoE model za coding agente, uvijek koristi reasoning',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    // POTVRĐENO uživo preko /api/v1/models (26.11.2026): pravi ID ima ':free' sufiks.
    // pricing: {prompt:'0', completion:'0'}, context_length: 1048576, modality: text+image->text
    id: 'inclusionai/ling-3.2-flash:free',
    name: 'Ling 3.2 Flash',
    provider: 'openrouter',
    tier: 'free',
    contextK: 1000,
    capabilities: ['chat', 'vision', 'tools', 'long-context', 'fast'],
    badge: '100% Besplatno',
    description: 'InclusionAI Ling 3.2 Flash — hibridni reasoning model, prima tekst i slike, 1M kontekst',
    usedIn: ['chat'],
    enabled: true,
  },

  // ── OPENROUTER PAID ─────────────────────────────────────────────────────────
  {
    id: 'deepseek/deepseek-chat',
    name: 'DeepSeek V3',
    provider: 'openrouter',
    tier: 'paid',
    contextK: 64,
    capabilities: ['chat', 'code', 'tools'],
    badge: 'Ultra jeftino',
    description: 'DeepSeek V3 — izvrsno za kod, ultra niska cijena',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'anthropic/claude-3.5-sonnet',
    name: 'Claude 3.5 Sonnet',
    provider: 'openrouter',
    tier: 'paid',
    contextK: 200,
    capabilities: ['chat', 'code', 'reasoning', 'vision', 'tools', 'long-context'],
    badge: 'Premium',
    description: 'Anthropic Claude 3.5 — vrh za analize i pisanje',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    // Plaćena varijanta istog modela (bez ':free') — veća pouzdanost/limit od besplatne.
    id: 'google/gemma-4-31b-it',
    name: 'Gemma 4 31B (Plaćeno)',
    provider: 'openrouter',
    tier: 'paid',
    contextK: 128,
    capabilities: ['chat', 'code', 'tools'],
    badge: 'Ultra jeftino',
    description: 'Google Gemma 4 31B — plaćena varijanta, veći rate-limit od besplatne ($0.10/$0.34 po 1M tokena)',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    // POTVRĐENO uživo preko /api/v1/models (26.11.2026): postoji i ':free' i
    // plaćena varijanta. Prvotna provjera stranice modela to nije pokazala
    // (vjerojatno prekasno ažurirana stranica) — ovo je ispravljeno na besplatni ID.
    id: 'google/gemma-4-31b-it:free',
    name: 'Gemma 4 31B',
    provider: 'openrouter',
    tier: 'free',
    contextK: 262,
    capabilities: ['chat', 'code', 'tools'],
    badge: '100% Besplatno',
    description: 'Google Gemma 4 31B — otvoreni model, besplatna varijanta na OpenRouteru',
    usedIn: ['chat'],
    enabled: true,
  },

  // ── OPENAI ──────────────────────────────────────────────────────────────────
  {
    id: 'gpt-4o-mini',
    name: 'GPT-4o Mini',
    provider: 'openai',
    tier: 'paid',
    contextK: 128,
    capabilities: ['chat', 'code', 'vision', 'tools'],
    badge: 'Ultra jeftino',
    description: 'OpenAI GPT-4o Mini — brz i jeftin multimodalni model',
    usedIn: ['chat'],
    enabled: true,
  },
  {
    id: 'gpt-4o',
    name: 'GPT-4o',
    provider: 'openai',
    tier: 'paid',
    contextK: 128,
    capabilities: ['chat', 'code', 'reasoning', 'vision', 'tools'],
    badge: 'Premium',
    description: 'OpenAI GPT-4o — najmoćniji OpenAI model',
    usedIn: ['chat'],
    enabled: true,
  },
];

// ─── STUDIO DEFAULT ──────────────────────────────────────────────────────────
// Studio uvijek koristi Nemotron na serveru kao primarni model za generiranje agenata.
export const STUDIO_DEFAULT_MODEL_ID = 'server:nemotron';
export const CHAT_DEFAULT_MODEL_ID   = 'nvidia/nemotron-3-ultra-550b-a55b:free';

// ─── LOKALNI STORAGE KLJUČEVI ────────────────────────────────────────────────
export const STORAGE_KEY_CHAT_MODEL   = 'aig:chat-model';
export const STORAGE_KEY_STUDIO_MODEL = 'aig:studio-model';

// ─── HELPER FUNKCIJE ─────────────────────────────────────────────────────────

export function getModelById(id: string, registry: ModelDefinition[] = STATIC_MODEL_REGISTRY): ModelDefinition | undefined {
  return registry.find((m) => m.id === id);
}

export function getChatModels(registry: ModelDefinition[] = STATIC_MODEL_REGISTRY): ModelDefinition[] {
  return registry.filter((m) => m.enabled && m.usedIn.includes('chat'));
}

export function getStudioModels(registry: ModelDefinition[] = STATIC_MODEL_REGISTRY): ModelDefinition[] {
  return registry.filter((m) => m.enabled && m.usedIn.includes('studio') && (isServerModel(m.id) || isDirectStudioModel(m.id)))
    .map(m => isDirectStudioModel(m.id) ? { ...m, name: 'Nemotron 3 Ultra 550B (Direktno)', badge: 'OpenRouter · Free', description: 'Izravno bez orkestratora, alata i provjera' } : m);
}

export function isServerModel(id: string): boolean {
  return id.startsWith('server:');
}

export function formatContextSize(contextK: number): string {
  if (contextK >= 1000) return `${contextK / 1000}M`;
  return `${contextK}K`;
}

export function isDirectStudioModel(id: string): boolean {
  return id === 'nvidia/nemotron-3-ultra-550b-a55b:free';
}
