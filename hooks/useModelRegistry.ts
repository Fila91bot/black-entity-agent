/**
 * useModelRegistry
 * React hook koji:
 * - Dinamički dohvaća modele s /api/models
 * - Odvojeno pamti Chat i Studio odabir u localStorage
 * - Omogućuje promjenu modela bez restartanja aplikacije
 */

'use client';

import { useState, useEffect, useCallback } from 'react';
import {
  ModelDefinition,
  CHAT_DEFAULT_MODEL_ID,
  STUDIO_DEFAULT_MODEL_ID,
  STORAGE_KEY_CHAT_MODEL,
  STORAGE_KEY_STUDIO_MODEL,
  getChatModels,
  getStudioModels,
  getModelById,
} from '@/lib/model-registry';

interface UseModelRegistryReturn {
  // Svi modeli
  allModels: ModelDefinition[];
  // Filtrirani po tabu
  chatModels: ModelDefinition[];
  studioModels: ModelDefinition[];
  // Odabrani modeli (odvojeno po tabu)
  selectedChatModel: string;
  selectedStudioModel: string;
  // Setteri
  setChatModel: (id: string) => void;
  setStudioModel: (id: string) => void;
  // Metapodaci
  getChatModelDef: () => ModelDefinition | undefined;
  getStudioModelDef: () => ModelDefinition | undefined;
  // Status dohvaćanja
  isLoading: boolean;
  error: string | null;
  // Ponovi dohvaćanje
  refresh: () => void;
}

export function useModelRegistry(): UseModelRegistryReturn {
  const [allModels, setAllModels] = useState<ModelDefinition[]>([]);
  const [isLoading, setIsLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [selectedChatModel, setSelectedChatModelState] = useState<string>(CHAT_DEFAULT_MODEL_ID);
  const [selectedStudioModel, setSelectedStudioModelState] = useState<string>(STUDIO_DEFAULT_MODEL_ID);

  // Inicijalni odabir iz localStorage
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const savedChat = localStorage.getItem(STORAGE_KEY_CHAT_MODEL);
    const savedStudio = localStorage.getItem(STORAGE_KEY_STUDIO_MODEL);
    if (savedChat) setSelectedChatModelState(savedChat);
    if (savedStudio) setSelectedStudioModelState(savedStudio);
  }, []);

  const fetchModels = useCallback(async () => {
    setIsLoading(true);
    setError(null);
    try {
      const res = await fetch('/api/models');
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const data: { models: ModelDefinition[]; source: string } = await res.json();
      setAllModels(data.models);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg);
      // Fallback: uvezi statički registar
      const { STATIC_MODEL_REGISTRY } = await import('@/lib/model-registry');
      setAllModels(STATIC_MODEL_REGISTRY);
    } finally {
      setIsLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchModels();
  }, [fetchModels]);

  const setChatModel = useCallback((id: string) => {
    setSelectedChatModelState(id);
    if (typeof window !== 'undefined') {
      localStorage.setItem(STORAGE_KEY_CHAT_MODEL, id);
    }
  }, []);

  const setStudioModel = useCallback((id: string) => {
    setSelectedStudioModelState(id);
    if (typeof window !== 'undefined') {
      localStorage.setItem(STORAGE_KEY_STUDIO_MODEL, id);
    }
  }, []);

  const chatModels = getChatModels(allModels);
  const studioModels = getStudioModels(allModels);

  const getChatModelDef = useCallback(
    () => getModelById(selectedChatModel, allModels),
    [selectedChatModel, allModels]
  );

  const getStudioModelDef = useCallback(
    () => getModelById(selectedStudioModel, allModels),
    [selectedStudioModel, allModels]
  );

  return {
    allModels,
    chatModels,
    studioModels,
    selectedChatModel,
    selectedStudioModel,
    setChatModel,
    setStudioModel,
    getChatModelDef,
    getStudioModelDef,
    isLoading,
    error,
    refresh: fetchModels,
  };
}
