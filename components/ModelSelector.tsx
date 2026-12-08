'use client';

import { useEffect, useRef, useState } from 'react';
import type { ModelDefinition } from '@/lib/model-registry';
import { formatContextSize } from '@/lib/model-registry';

interface ModelSelectorProps {
  models: ModelDefinition[];
  selectedId: string;
  onChange: (id: string) => void;
  disabled?: boolean;
  /** Zadržano radi kompatibilnosti s pozivima iz page.tsx — novi dizajn je uvijek kompaktan. */
  compact?: boolean;
}

export default function ModelSelector({ models, selectedId, onChange, disabled }: ModelSelectorProps) {
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);

  const selected = models.find((m) => m.id === selectedId) ?? models[0];

  useEffect(() => {
    const onClickOutside = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onClickOutside);
    return () => document.removeEventListener('mousedown', onClickOutside);
  }, []);

  return (
    <div className="gw-model-select" ref={wrapRef}>
      <button
        type="button"
        className="gw-model-select-trigger"
        disabled={disabled || models.length === 0}
        onClick={() => setOpen((v) => !v)}
        title={selected?.name}
      >
        <span className={`gw-dot ${selected?.tier === 'paid' ? 'paid' : ''}`} />
        <span className="gw-name">{selected ? selected.name : 'Nema modela'}</span>
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2}>
          <path strokeLinecap="round" strokeLinejoin="round" d="M6 9l6 6 6-6" />
        </svg>
      </button>

      {open && (
        <div className="gw-model-panel">
          {models.length === 0 && <div className="gw-model-empty">Nema dostupnih modela.</div>}
          {models.map((m) => (
            <div
              key={m.id}
              className={`gw-model-option ${m.id === selectedId ? 'selected' : ''}`}
              onClick={() => {
                onChange(m.id);
                setOpen(false);
              }}
            >
              <div className="gw-model-option-top">
                <span className={`gw-dot ${m.tier === 'paid' ? 'paid' : ''}`} />
                <span>{m.name}</span>
                <span className={`gw-model-badge ${m.tier}`} style={{ marginLeft: 'auto' }}>
                  {m.tier === 'free' ? 'Besplatno' : 'Plaćeno'}
                </span>
              </div>
              <div className="gw-model-option-meta">
                <span>{formatContextSize(m.contextK)} ctx</span>
                <span>·</span>
                <span>{m.provider}</span>
                {m.capabilities.includes('vision') && (
                  <>
                    <span>·</span>
                    <span>vision</span>
                  </>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
