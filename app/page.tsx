'use client';

import { useChat } from '@ai-sdk/react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { useState, useRef, useEffect } from 'react';
import { useModelRegistry } from '@/hooks/useModelRegistry';
import ModelSelector from '@/components/ModelSelector';
import dynamic from 'next/dynamic';

const StudioCodeEditor = dynamic(() => import('@/components/StudioCodeEditor'), { ssr: false });
import { getModelById, isDirectStudioModel } from '@/lib/model-registry';

const runLabels: Record<string, string> = {
  VERIFIED: 'Dovršeno',
  VERIFICATION_FAILED: 'Provjera nije prošla',
  PARTIAL: 'Model je prekinuo odgovor',
  PROVIDER_ERROR: 'Greška pružatelja modela',
  STEP_LIMIT: 'Dosegnut limit koraka',
  STARTUP_ERROR: 'Greška pri pokretanju',
  UNKNOWN: 'Završetak nepotvrđen',
};

interface GeneratedAgent {
  run_id?: string;
  status?: string;
  agentName: string;
  role: string;
  tagline: string;
  systemPrompt: string;
  tools: Array<{
    name: string;
    description: string;
    zodSchemaCode: string;
    implementationSnippet: string;
  }>;
  samplePrompts: string[];
  fullCode: string;
  fileCount?: number;
  source?: 'server' | 'sync' | 'direct';
  verificationPassed?: boolean;
  verificationFailed?: boolean;
  log?: string;
}

function filesToFileList(files: File[]): FileList {
  const dt = new DataTransfer();
  files.forEach((f) => dt.items.add(f));
  return dt.files;
}

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

const RING_TICKS = 28;
const BUILD_STEPS = ['analiziram upit', 'biram alate', 'pišem kod', 'provjeravam'];

function BuildRing({ litCount, stepLabel }: { litCount: number; stepLabel: string }) {
  const ticks = Array.from({ length: RING_TICKS }, (_, i) => {
    const angle = (i / RING_TICKS) * Math.PI * 2;
    const r1 = 82, r2 = 98, cx = 100, cy = 100;
    return {
      x1: (cx + Math.cos(angle) * r1).toFixed(3),
      y1: (cy + Math.sin(angle) * r1).toFixed(3),
      x2: (cx + Math.cos(angle) * r2).toFixed(3),
      y2: (cy + Math.sin(angle) * r2).toFixed(3),
      lit: i < litCount,
    };
  });

  const pct = Math.round((litCount / RING_TICKS) * 100);

  return (
    <div className="gw-ring-wrap">
      <svg viewBox="0 0 200 200" style={{ transform: 'rotate(-90deg)' }}>
        {ticks.map((t, i) => (
          <line
            key={i}
            x1={t.x1}
            y1={t.y1}
            x2={t.x2}
            y2={t.y2}
            className={`gw-tick ${t.lit ? 'lit' : ''}`}
          />
        ))}
      </svg>
      <div className="gw-ring-center">
        <div className="gw-ring-pct">{pct}%</div>
        <div className="gw-ring-label">{stepLabel}</div>
      </div>
    </div>
  );
}

export default function Home() {
  const [activeTab, setActiveTab] = useState<'chat' | 'studio'>('studio');

  const {
    chatModels,
    studioModels,
    selectedChatModel,
    selectedStudioModel,
    setChatModel,
    setStudioModel,
    error: modelsError,
  } = useModelRegistry();

  const selectedChatModelDef = getModelById(selectedChatModel, chatModels.length ? chatModels : []);

  const [chatInput, setChatInput] = useState('');
  const messagesEndRef = useRef<HTMLDivElement>(null);

  const { messages, sendMessage, status, stop, error } = useChat();
  const isStreaming = status === 'streaming' || status === 'submitted';

  const [messageModels, setMessageModels] = useState<Record<string, string>>({});
  const pendingModelNameRef = useRef<string>(selectedChatModelDef?.name ?? 'Model');

  useEffect(() => {
    const missing = messages.filter((m) => m.role !== 'user' && !(m.id in messageModels));
    if (missing.length === 0) return;
    setMessageModels((prev) => {
      const next = { ...prev };
      for (const m of missing) {
        if (!(m.id in next)) {
          next[m.id] = pendingModelNameRef.current;
        }
      }
      return next;
    });
  }, [messages, messageModels]);

  const [attachments, setAttachments] = useState<File[]>([]);
  const [previews, setPreviews] = useState<Record<string, string>>({});
  const previewsRef = useRef<Record<string, string>>({});
  const [isDraggingFile, setIsDraggingFile] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const fileKey = (f: File) => `${f.name}-${f.size}-${f.lastModified}`;

  useEffect(() => {
    const next: Record<string, string> = {};
    attachments.forEach((f) => {
      if (f.type.startsWith('image/')) {
        const key = fileKey(f);
        next[key] = previews[key] ?? URL.createObjectURL(f);
      }
    });
    Object.entries(previews).forEach(([key, url]) => {
      if (!next[key]) URL.revokeObjectURL(url);
    });
    previewsRef.current = next;
    setPreviews(next);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [attachments]);

  useEffect(() => {
    return () => {
      Object.values(previewsRef.current).forEach((url) => URL.revokeObjectURL(url));
    };
  }, []);

  const addFiles = (incoming: FileList | File[] | null | undefined) => {
    if (!incoming) return;
    const arr = Array.from(incoming);
    if (arr.length === 0) return;
    setAttachments((prev) => {
      const existingKeys = new Set(prev.map(fileKey));
      const fresh = arr.filter((f) => !existingKeys.has(fileKey(f)));
      return [...prev, ...fresh];
    });
  };

  const removeAttachment = (index: number) => {
    setAttachments((prev) => prev.filter((_, i) => i !== index));
  };

  const handleDragOver = (e: React.DragEvent) => {
    e.preventDefault();
    if (e.dataTransfer.types.includes('Files')) setIsDraggingFile(true);
  };
  const handleDragLeave = (e: React.DragEvent) => {
    e.preventDefault();
    setIsDraggingFile(false);
  };
  const handleDrop = (e: React.DragEvent) => {
    e.preventDefault();
    setIsDraggingFile(false);
    addFiles(e.dataTransfer.files);
  };
  const handlePaste = (e: React.ClipboardEvent) => {
    if (e.clipboardData?.files && e.clipboardData.files.length > 0) {
      addFiles(e.clipboardData.files);
    }
  };

  const hasImageAttachment = attachments.some((f) => f.type.startsWith('image/'));
  const selectedModelHasVision = selectedChatModelDef?.capabilities.includes('vision') ?? false;
  const showVisionWarning = hasImageAttachment && !selectedModelHasVision;

  useEffect(() => {
    messagesEndRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [messages, status]);

  const [studioPrompt, setStudioPrompt] = useState('');
  const [specialization, setSpecialization] = useState('fullstack');
  const directStudio = isDirectStudioModel(selectedStudioModel);
  const [isGeneratingAgent, setIsGeneratingAgent] = useState(false);
  const [generatedAgent, setGeneratedAgent] = useState<GeneratedAgent | null>(null);
  const [studioError, setStudioError] = useState<string | null>(null);
  const [copiedCode, setCopiedCode] = useState(false);

  const pollTimerRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const [liveLogTail, setLiveLogTail] = useState<string[]>([]);

  const stopPolling = () => {
    if (pollTimerRef.current) {
      clearInterval(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  };

  useEffect(() => {
    return () => stopPolling();
  }, []);

  const [ringLit, setRingLit] = useState(0);
  const [ringStepIdx, setRingStepIdx] = useState(0);
  const [showResult, setShowResult] = useState(false);
  const ringTimerRef = useRef<ReturnType<typeof setInterval> | null>(null);

  useEffect(() => {
    if (isGeneratingAgent) {
      setShowResult(false);
      setRingLit(0);
      setRingStepIdx(0);
      let n = 0;
      ringTimerRef.current = setInterval(() => {
        n += 1;
        setRingLit((prev) => (prev + 1) % RING_TICKS);
        setRingStepIdx(Math.min(BUILD_STEPS.length - 1, Math.floor((n / 6) % BUILD_STEPS.length)));
      }, 400);
      return () => {
        if (ringTimerRef.current) clearInterval(ringTimerRef.current);
      };
    }

    if (ringTimerRef.current) {
      clearInterval(ringTimerRef.current);
      ringTimerRef.current = null;
    }
    if (generatedAgent) {
      setRingLit(RING_TICKS);
      const t = setTimeout(() => setShowResult(true), 320);
      return () => clearTimeout(t);
    }
  }, [isGeneratingAgent, generatedAgent]);

  const handleChatSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = chatInput.trim();
    if ((!trimmed && attachments.length === 0) || isStreaming) return;

    pendingModelNameRef.current = selectedChatModelDef?.name ?? selectedChatModel;

    sendMessage(
      {
        text: trimmed || 'Analiziraj priloženo.',
        files: attachments.length > 0 ? filesToFileList(attachments) : undefined,
      },
      { body: { selectedModel: selectedChatModel } }
    );

    setChatInput('');
    setAttachments([]);
  };

  const fetchStudioResult = async (id: string) => {
    try {
      const res = await fetch('/api/studio/result?run_id=' + encodeURIComponent(id), { cache: 'no-store' });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(data.error || `Greška dohvaćanja rezultata: ${res.status}`);
      }
      if (data.run_id !== id) throw new Error('Rezultat pripada drugom zadatku.');
      setGeneratedAgent(data as GeneratedAgent);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setStudioError(msg);
    } finally {
      setIsGeneratingAgent(false);
    }
  };

  const pollStudioStatus = (id: string) => {
    stopPolling();
    let consecutiveFailures = 0;
    const MAX_POLL_FAILURES = 5;

    let pending = false;
    pollTimerRef.current = setInterval(async () => {
      if (pending) return;
      pending = true;
      try {
        const res = await fetch('/api/studio/status?run_id=' + encodeURIComponent(id), { cache: 'no-store' });
        const data = await res.json().catch(() => ({}));
        if (res.status === 409 || (res.ok && data.run_id !== id)) {
          stopPolling();
          setStudioError('Drugi je zadatak zamijenio ovaj rezultat.');
          setIsGeneratingAgent(false);
          return;
        }
        if (!res.ok) {
          consecutiveFailures += 1;
          if (consecutiveFailures >= MAX_POLL_FAILURES) {
            stopPolling();
            setStudioError(data.error || 'Izgubljena veza sa serverom ili SSH tunelom. Provjeri tunel i pokušaj ponovno.');
            setIsGeneratingAgent(false);
          }
          return;
        }
        consecutiveFailures = 0;
        if (Array.isArray(data?.logTail)) {
          setLiveLogTail(data.logTail.slice(-14));
        }
        if (data?.agent && data.agent.running === false) {
          stopPolling();
          await fetchStudioResult(id);
        }
      } catch {
        consecutiveFailures += 1;
        if (consecutiveFailures >= MAX_POLL_FAILURES) {
          stopPolling();
          setStudioError('Izgubljena veza sa serverom ili SSH tunelom. Provjeri tunel i pokušaj ponovno.');
          setIsGeneratingAgent(false);
        }
      } finally {
        pending = false;
      }
    }, 4000);
  };

  const handleGenerateAgent = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = studioPrompt.trim();
    if (!trimmed || isGeneratingAgent) return;

    setIsGeneratingAgent(true);
    setStudioError(null);
    setGeneratedAgent(null);
    setLiveLogTail([]);

    try {
      const res = await fetch('/api/studio', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          prompt: trimmed,
          specialization,
          studioModel: selectedStudioModel,
        }),
      });

      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(data.error || `Greška servera: ${res.status}`);
      }

      if (data.mode === 'sync' && data.agent) {
        setGeneratedAgent(data.agent as GeneratedAgent);
        setIsGeneratingAgent(false);
        return;
      }

      if (data.mode === 'async' && data.started) {
        pollStudioStatus(data.run_id);
        return;
      }

      throw new Error('Neočekivan odgovor servera.');
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setStudioError(msg);
      setIsGeneratingAgent(false);
    }
  };

  const resetStudio = () => {
    stopPolling();
    setGeneratedAgent(null);
    setShowResult(false);
    setRingLit(0);
    setStudioError(null);
    setLiveLogTail([]);
  };

  const copyToClipboard = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedCode(true);
      setTimeout(() => setCopiedCode(false), 2000);
    } catch {
      setCopiedCode(false);
      window.alert('Kopiranje nije uspjelo. Označi kod u editoru i kopiraj ga ručno.');
    }
  };

  const QUICK_TEMPLATES = [
    { label: 'SQL Optimizer', prompt: 'Agent za optimizaciju SQL indeksa i execution planova u PostgreSQL bazi.', spec: 'database' },
    { label: 'Next.js Auditor', prompt: 'Agent za reviziju Next.js 16 aplikacije, sigurnost API ruta i optimizaciju bundle veličine.', spec: 'frontend' },
    { label: 'Go Concurrency', prompt: 'Agent za analizu Go mikroservisa, otkrivanje goroutine leakova i optimizaciju kanala.', spec: 'concurrency' },
  ];

  const CHAT_SUGGESTIONS = [
    { title: 'Vrijeme uživo', text: 'Kakvo je vrijeme danas u Zagrebu?' },
    { title: 'Kalkulator', text: 'Izračunaj 18% od 3450 podijeljeno s 4' },
    { title: 'Točno vrijeme', text: 'Koji je točan sat i datum u Hrvatskoj?' },
  ];

  return (
    <div className="flex flex-col h-screen overflow-hidden">
      <header className="gw-header">
        <div className="gw-header-left">
          {activeTab === 'chat' ? (
            <ModelSelector models={chatModels} selectedId={selectedChatModel} onChange={setChatModel} disabled={isStreaming} />
          ) : (
            <ModelSelector models={studioModels} selectedId={selectedStudioModel} onChange={setStudioModel} disabled={isGeneratingAgent} />
          )}

          <div className="gw-mode-toggle">
            <button type="button" className={activeTab === 'studio' ? 'active' : ''} onClick={() => setActiveTab('studio')}>
              Build
            </button>
            <button type="button" className={activeTab === 'chat' ? 'active' : ''} onClick={() => setActiveTab('chat')}>
              Chat
            </button>
          </div>
        </div>

        {activeTab === 'chat' && (
          <button
            type="button"
            className="gw-icon-btn"
            onClick={() => fileInputRef.current?.click()}
            disabled={isStreaming}
            title="Priloži sliku ili dokument"
          >
            <svg viewBox="0 0 24 24">
              <path d="M21 12.5l-8.5 8.5a4 4 0 01-5.66-5.66l9-9a2.5 2.5 0 013.54 3.54l-9 9a1 1 0 01-1.42-1.42l8-8" />
            </svg>
          </button>
        )}
      </header>

      {modelsError && (
        <div className="gw-warning-banner" style={{ maxWidth: 'none', margin: 0, borderRadius: 0 }}>
          Greška pri dohvaćanju modela: {modelsError}. Koristi se statički katalog.
        </div>
      )}

      <input
        ref={fileInputRef}
        type="file"
        multiple
        accept="image/*,.pdf,.txt,.md,.csv,.json,.ts,.tsx,.js,.jsx,.py,.go,.sql"
        className="hidden"
        onChange={(e) => {
          addFiles(e.target.files);
          e.target.value = '';
        }}
      />

      {activeTab === 'studio' && (
        <main className="flex-1 overflow-y-auto">
          <div className="max-w-3xl w-full mx-auto px-6 py-10 flex flex-col items-center gap-10">
            {!showResult && (
              <div className="gw-build-stage">
                <BuildRing litCount={isGeneratingAgent || generatedAgent ? ringLit : 0} stepLabel={isGeneratingAgent ? (directStudio ? 'generiranje' : BUILD_STEPS[ringStepIdx]) : 'spremno'} />
                <div style={{ fontFamily: 'var(--font-mono)', fontSize: 12.5, color: 'var(--ink-muted)', textAlign: 'center', maxWidth: 420 }}>
                  {isGeneratingAgent
                    ? directStudio ? 'Nemotron generira odgovor preko OpenRoutera. Build i testovi se ne pokreću.' : <>Agent stvarno radi na serveru — <b style={{ color: 'var(--ink)' }}>{BUILD_STEPS[ringStepIdx]}</b>. Ovo može trajati od par minuta do preko sat vremena, ovisno o zadatku.</>
                    : 'Opiši agenta ispod i pritisni Generiraj agenta.'}
                </div>

                {isGeneratingAgent && liveLogTail.length > 0 && (
                  <pre
                    style={{
                      width: '100%',
                      maxHeight: 180,
                      overflow: 'auto',
                      fontFamily: 'var(--font-mono)',
                      fontSize: 11,
                      lineHeight: 1.5,
                      color: 'var(--ink-muted)',
                      background: 'var(--surface)',
                      border: '1px solid var(--line)',
                      borderRadius: 10,
                      padding: 12,
                      margin: 0,
                      whiteSpace: 'pre-wrap',
                    }}
                  >
                    {liveLogTail.join('\n')}
                  </pre>
                )}
              </div>
            )}

            {showResult && generatedAgent && (
              <div className="w-full flex flex-col gap-5">
                <div className="flex items-start justify-between gap-4 gw-result-head" style={{ borderBottom: '1px solid var(--line)', paddingBottom: 14 }}>
                  <div>
                    <div className="flex items-center gap-2">
                      <h2>{generatedAgent.agentName}</h2>
                      <span className="gw-pill-tag">
                        {generatedAgent.source === 'direct' ? 'direct · neprovjereno' : generatedAgent.source !== 'server' ? 'neprovjereno' : generatedAgent.verificationFailed ? 'provjera NIJE prošla' : generatedAgent.verificationPassed ? 'provjereno' : 'provjera nepotvrđena'}
                      </span>
                    </div>
                    {generatedAgent.run_id && (
                      <p className="gw-eyebrow" title={generatedAgent.run_id}>
                        {runLabels[generatedAgent.status ?? 'UNKNOWN'] ?? runLabels.UNKNOWN} · {generatedAgent.run_id.slice(0, 10)}
                      </p>
                    )}
                    <p style={{ fontSize: 12.5, color: 'var(--ember-bright)', margin: '4px 0 0', fontWeight: 500 }}>{generatedAgent.role}</p>
                    <p style={{ fontSize: 12.5, color: 'var(--ink-muted)', margin: '4px 0 0' }}>{generatedAgent.tagline}</p>
                  </div>
                  <button type="button" className="gw-chip" onClick={resetStudio} style={{ flexShrink: 0 }}>
                    Novi agent
                  </button>
                </div>

                {generatedAgent.verificationFailed && (
                  <div className="gw-error-banner" style={{ maxWidth: 'none' }}>
                    Finalna build/test provjera na serveru NIJE prošla. Kod ispod je stanje projekta u tom trenutku — prije korištenja provjeri log ispod ili pokreni provjere ručno.
                  </div>
                )}

                {generatedAgent.source !== 'direct' && <div>
                  <div className="gw-eyebrow">{generatedAgent.source === 'server' ? 'README.md' : 'System prompt & pravila rada'}</div>
                  <pre className="gw-code-body" style={{ background: 'var(--surface)', border: '1px solid var(--line)', borderRadius: 10, whiteSpace: 'pre-wrap' }}>
                    {generatedAgent.systemPrompt}
                  </pre>
                </div>}

                {generatedAgent.tools && generatedAgent.tools.length > 0 && (
                  <div>
                    <div className="gw-eyebrow">Alati ({generatedAgent.tools.length})</div>
                    <div className="flex flex-col gap-2.5">
                      {generatedAgent.tools.map((t, idx) => (
                        <div key={idx} className="gw-tool-row">
                          <div className="gw-tool-row-head">
                            <span className="fn">{t.name}</span>
                            <span style={{ color: 'var(--ink-muted)' }}>— {t.description}</span>
                          </div>
                          <pre className="gw-code-body" style={{ maxHeight: 160 }}>{t.zodSchemaCode}</pre>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                {generatedAgent.fullCode && (
                  <div className="gw-editor">
                    <div className="gw-editor-bar">
                      <span className="fname">
                        {generatedAgent.source === 'server'
                          ? `izvorni kod${generatedAgent.fileCount ? ` (${generatedAgent.fileCount} datoteka)` : ''}`
                          : generatedAgent.source === 'direct' ? 'Odgovor modela' : 'agent.ts'}
                      </span>
                      <button type="button" className={`gw-copy-btn ${copiedCode ? 'copied' : ''}`} onClick={() => copyToClipboard(generatedAgent.fullCode)}>
                        <svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2" /><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1" /></svg>
                        {copiedCode ? 'Copied' : 'Copy code'}
                      </button>
                    </div>
                    <StudioCodeEditor code={generatedAgent.fullCode} source={generatedAgent.source} />
                  </div>
                )}

                {generatedAgent.log && (
                  <details>
                    <summary style={{ cursor: 'pointer', fontSize: 12.5, color: 'var(--ink-muted)' }}>Prikaži cijeli log izvršavanja</summary>
                    <pre className="gw-code-body" style={{ marginTop: 8, maxHeight: 320 }}>{generatedAgent.log}</pre>
                  </details>
                )}
              </div>
            )}

            <div className="gw-spec-card w-full">
              <div className="gw-eyebrow">{directStudio ? 'Direktno · bez orkestratora' : 'AI arhitekt · orkestrator'}</div>
              <h2 style={{ fontFamily: 'var(--font-display)', fontSize: 20, fontWeight: 700, margin: '0 0 14px' }}>
                Izradi specijaliziranog agenta
              </h2>

              <form onSubmit={handleGenerateAgent} className="flex flex-col gap-4">
                <div>
                  <label className="gw-field-label">Svrha i zadaci agenta</label>
                  <textarea
                    rows={4}
                    value={studioPrompt}
                    onChange={(e) => setStudioPrompt(e.target.value)}
                    placeholder="Npr. Trebam agenta za optimizaciju SQL indeksa i execution planova…"
                    className="gw-textarea"
                  />
                </div>

                {!directStudio && <div>
                  <label className="gw-field-label">Kategorija / domena</label>
                  <select value={specialization} onChange={(e) => setSpecialization(e.target.value)} className="gw-select">
                    <option value="database">Database &amp; SQL Optimization</option>
                    <option value="security">Security &amp; Vulnerability Audit</option>
                    <option value="concurrency">Go / High-Concurrency Backend</option>
                    <option value="frontend">Next.js &amp; Frontend Performance</option>
                    <option value="devops">DevOps, Docker &amp; CI/CD</option>
                    <option value="fullstack">Full-Stack Development</option>
                  </select>
                </div>}

                <div className="flex flex-wrap gap-1.5 pt-1">
                  {QUICK_TEMPLATES.map((t) => (
                    <button
                      key={t.label}
                      type="button"
                      className="gw-chip"
                      onClick={() => {
                        setStudioPrompt(t.prompt);
                        setSpecialization(t.spec);
                      }}
                    >
                      {t.label}
                    </button>
                  ))}
                </div>

                <button type="submit" disabled={isGeneratingAgent || !studioPrompt.trim()} className="gw-run-btn" style={{ marginTop: 4 }}>
                  {isGeneratingAgent ? (
                    <>
                      <span className="gw-spinner" />
                      Generiram…
                    </>
                  ) : (
                    'Generiraj agenta'
                  )}
                </button>
              </form>

              {studioError && <div className="gw-error-banner" style={{ marginTop: 14, maxWidth: 'none' }}>{studioError}</div>}
            </div>
          </div>
        </main>
      )}

      {activeTab === 'chat' && (
        <div className="flex-1 flex flex-col overflow-hidden" onDragOver={handleDragOver} onDragLeave={handleDragLeave} onDrop={handleDrop}>
          <main className="gw-chat-scroll">
            {messages.length === 0 ? (
              <div className="gw-empty-state">
                <h2>AI Gateway Chat</h2>
                <p style={{ maxWidth: 420, fontSize: 12.5 }}>
                  Razgovaraj s modelom, testiraj ugrađene alate, ili priloži sliku/dokument klikom na spajalicu gore desno, povlačenjem ili lijepljenjem (Ctrl+V).
                </p>
                <div className="gw-suggestion-grid">
                  {CHAT_SUGGESTIONS.map((s) => (
                    <button key={s.title} type="button" className="gw-suggestion-card" onClick={() => setChatInput(s.text)}>
                      <div className="title">{s.title}</div>
                      <div>{s.text}</div>
                    </button>
                  ))}
                </div>
              </div>
            ) : (
              <>
                {messages.map((message) => {
                  const isUser = message.role === 'user';
                  return (
                    <div key={message.id} className={`gw-msg ${isUser ? 'gw-msg-user' : 'gw-msg-assistant'}`}>
                      {!isUser && <span className="gw-tag">{messageModels[message.id] ?? selectedChatModelDef?.name ?? 'Model'}</span>}
                      {message.parts.map((part, index) => {
                        if (part.type === 'text') {
                          // Korisnikova poruka: običan tekst. Odgovor modela: markdown (naslovi, tablice, kod...).
                          if (isUser) {
                            return (
                              <div key={`${message.id}-${index}`} style={{ whiteSpace: 'pre-wrap' }}>
                                {part.text}
                              </div>
                            );
                          }
                          return (
                            <div key={`${message.id}-${index}`} className="gw-md">
                              <ReactMarkdown
                                remarkPlugins={[remarkGfm]}
                                components={{
                                  a: ({ ...props }) => <a {...props} target="_blank" rel="noopener noreferrer" />,
                                }}
                              >
                                {part.text}
                              </ReactMarkdown>
                            </div>
                          );
                        }

                        // Razmišljanje modela (reasoning): sklopljeno, da se vidi da model radi.
                        if (part.type === 'reasoning') {
                          const r = part as unknown as { text: string; state?: string };
                          if (!r.text?.trim()) return null;
                          return (
                            <details key={`${message.id}-${index}`} className="gw-tool-chip">
                              <summary style={{ cursor: 'pointer' }}>
                                <span className="label">🧠 {r.state === 'streaming' ? 'razmišlja...' : 'razmišljanje'}</span>{' '}
                                <span>{r.text.trim().split('\n').pop()?.slice(0, 120)}</span>
                              </summary>
                              <pre style={{ margin: '6px 0 0', whiteSpace: 'pre-wrap' }}>{r.text}</pre>
                            </details>
                          );
                        }

                        if (part.type === 'file') {
                          const filePart = part as unknown as { mediaType?: string; url: string; filename?: string };
                          const isImage = filePart.mediaType?.startsWith('image/');
                          if (isImage) {
                            return (
                              <a key={`${message.id}-${index}`} href={filePart.url} target="_blank" rel="noopener noreferrer">
                                {/* eslint-disable-next-line @next/next/no-img-element */}
                                <img src={filePart.url} alt={filePart.filename || 'Priložena slika'} className="gw-img-attach" />
                              </a>
                            );
                          }
                          return (
                            <a key={`${message.id}-${index}`} href={filePart.url} download={filePart.filename} className="gw-file-chip">
                              {filePart.filename || 'Datoteka'}
                            </a>
                          );
                        }

                        if (part.type.startsWith('tool-')) {
                          const toolName = part.type.replace('tool-', '');

                          // Web pretraga: pokaži samo upit i linkove, ne cijeli JSON
                          if (toolName === 'webSearch') {
                            const ws = part as unknown as {
                              input?: { query?: string };
                              output?: { rezultati?: { naslov: string; url: string }[]; greska?: string };
                            };
                            return (
                              <div key={`${message.id}-${index}`} className="gw-tool-chip">
                                <span className="label">🔎 pretraga weba: {ws.input?.query ?? '...'}</span>
                                {ws.output?.greska && <div style={{ marginTop: 4 }}>{ws.output.greska}</div>}
                                {ws.output?.rezultati && (
                                  <ul style={{ margin: '4px 0 0', paddingLeft: 18 }}>
                                    {ws.output.rezultati.map((r) => (
                                      <li key={r.url}>
                                        <a href={r.url} target="_blank" rel="noopener noreferrer">{r.naslov || r.url}</a>
                                      </li>
                                    ))}
                                  </ul>
                                )}
                              </div>
                            );
                          }

                          // Ostali alati: jedan kratki red sažetka, a detalji (JSON) sklopljeni ispod.
                          const tp = part as unknown as {
                            state?: string;
                            input?: Record<string, unknown>;
                            output?: Record<string, unknown>;
                          };
                          const out = tp.output;
                          let icon = '🔧';
                          let summary = 'radim...';

                          if (toolName === 'getWeather') {
                            icon = '🌤️';
                            const t = out?.trenutno as { opis?: string; temperatura?: string } | undefined;
                            const dani = (out?.prognoza as { datum: string; opis: string; min: string; max: string }[] | undefined) ?? [];
                            summary = out
                              ? out.lokacija
                                ? `${out.lokacija}: sada ${t?.temperatura ?? '?'}${t?.opis ? `, ${t.opis}` : ''}` +
                                  (dani.length ? ` · ${dani.map((d) => `${d.datum.slice(5)} ${d.min}/${d.max} ${d.opis}`).join(' · ')}` : '')
                                : String(out.poruka ?? out.napomena ?? '')
                              : `vrijeme za ${String(tp.input?.location ?? '...')}`;
                          } else if (toolName === 'getCurrentTime') {
                            icon = '🕒';
                            summary = out ? String(out.formatirano ?? '') : 'dohvaćam vrijeme...';
                          } else if (toolName === 'calculate') {
                            icon = '🧮';
                            summary = out
                              ? out.greska
                                ? String(out.greska)
                                : `${String(out.izraz)} = ${String(out.rezultat)}`
                              : `računam ${String(tp.input?.expression ?? '')}`;
                          }

                          return (
                            <details key={`${message.id}-${index}`} className="gw-tool-chip">
                              <summary style={{ cursor: 'pointer' }}>
                                <span className="label">{icon} {toolName}</span>{' '}
                                <span>{summary}</span>
                              </summary>
                              <pre style={{ margin: '6px 0 0' }}>{JSON.stringify({ ulaz: tp.input, izlaz: tp.output }, null, 2)}</pre>
                            </details>
                          );
                        }

                        return null;
                      })}
                    </div>
                  );
                })}

                {isStreaming && (
                  <div className="gw-typing">
                    <span />
                    <span />
                    <span />
                  </div>
                )}

                {error && <div className="gw-error-banner">Greška: {error.message || 'Neuspjela komunikacija s modelom.'}</div>}

                <div ref={messagesEndRef} />
              </>
            )}
          </main>

          {showVisionWarning && (
            <div className="gw-warning-banner">
              Odabrani model ({selectedChatModelDef?.name}) vjerojatno ne podržava analizu slika. Odaberi model s vision sposobnošću za bolje rezultate.
            </div>
          )}

          {attachments.length > 0 && (
            <div className="gw-attach-preview">
              {attachments.map((file, idx) => {
                const isImage = file.type.startsWith('image/');
                const preview = previews[fileKey(file)];
                return (
                  <div key={fileKey(file)} className="gw-attach-chip">
                    {/* eslint-disable-next-line @next/next/no-img-element */}
                    {isImage && preview ? <img src={preview} alt={file.name} /> : <span className="gw-file-icon">·</span>}
                    <div className="flex flex-col leading-tight">
                      <span style={{ maxWidth: 120, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{file.name}</span>
                      <span style={{ fontSize: 10, color: 'var(--ink-faint)' }}>{formatFileSize(file.size)}</span>
                    </div>
                    <button type="button" className="gw-attach-chip-remove" onClick={() => removeAttachment(idx)} title="Ukloni privitak">
                      ×
                    </button>
                  </div>
                );
              })}
            </div>
          )}

          <div className="gw-input-dock">
            <form onSubmit={handleChatSubmit} className={`gw-input-bar ${isDraggingFile ? 'dragging' : ''}`}>
              <input
                value={chatInput}
                placeholder={isDraggingFile ? 'Ispusti datoteku ovdje…' : 'Napiši poruku, zalijepi (Ctrl+V) ili priloži sliku…'}
                onChange={(e) => setChatInput(e.target.value)}
                onPaste={handlePaste}
                disabled={isStreaming}
              />
              {isStreaming && (
                <button type="button" className="gw-stop-btn" onClick={stop}>
                  Stop
                </button>
              )}
              <button type="submit" disabled={isStreaming || (!chatInput.trim() && attachments.length === 0)} className="gw-send-btn">
                <svg viewBox="0 0 24 24"><path d="M2 21l21-9L2 3v7l15 2-15 2z" /></svg>
              </button>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
