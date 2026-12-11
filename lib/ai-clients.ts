import { createOpenAI } from '@ai-sdk/openai';

/** Shared OpenAI provider client for Chat and Studio routes. */
export const openaiClient = createOpenAI({
  apiKey: process.env.OPENAI_API_KEY,
});

/** Shared OpenRouter provider client configured with local referer headers. */
export const openrouterClient = createOpenAI({
  baseURL: 'https://openrouter.ai/api/v1',
  apiKey: process.env.OPENROUTER_API_KEY,
  headers: {
    'HTTP-Referer': 'http://localhost:3000',
    'X-Title': 'AI Gateway',
  },
});
