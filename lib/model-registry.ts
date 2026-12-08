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
    usedIn: ['chat'],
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
    usedIn: ['chat', 'studio'],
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
    contextK: 128,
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
  return registry.filter((m) => m.enabled && m.usedIn.includes('studio'));
}

export function isServerModel(id: string): boolean {
  return id.startsWith('server:');
}

export function isOpenRouterModel(id: string, registry: ModelDefinition[] = STATIC_MODEL_REGISTRY): boolean {
  const model = getModelById(id, registry);
  return model?.provider === 'openrouter';
}

export function getCapabilityLabel(cap: Capability): string {
  const labels: Record<Capability, string> = {
    chat: '💬 Chat',
    code: '💻 Kod',
    reasoning: '🧠 Razmišljanje',
    vision: '👁️ Vizija',
    tools: '🔧 Alati',
    'long-context': '📚 Dugi kontekst',
    fast: '⚡ Brz',
  };
  return labels[cap] ?? cap;
}

export function formatContextSize(contextK: number): string {
  if (contextK >= 1000) return `${contextK / 1000}M`;
  return `${contextK}K`;
}

export function getProviderLabel(provider: Provider): string {
  const labels: Record<Provider, string> = {
    openrouter: 'OpenRouter',
    openai: 'OpenAI',
    server: '🖥️ Server',
  };
  return labels[provider] ?? provider;
}

export function getProviderColor(provider: Provider): string {
  const colors: Record<Provider, string> = {
    openrouter: 'text-purple-600 dark:text-purple-400',
    openai: 'text-green-600 dark:text-green-400',
    server: 'text-orange-600 dark:text-orange-400',
  };
  return colors[provider] ?? 'text-zinc-500';
}

export function getTierColor(tier: ModelTier): string {
  return tier === 'free'
    ? 'bg-emerald-100 dark:bg-emerald-950/60 text-emerald-800 dark:text-emerald-300 border-emerald-300 dark:border-emerald-800'
    : 'bg-amber-100 dark:bg-amber-950/60 text-amber-800 dark:text-amber-300 border-amber-300 dark:border-amber-800';
}
