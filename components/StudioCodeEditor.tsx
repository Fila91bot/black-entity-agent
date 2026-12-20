'use client';

import Editor from '@monaco-editor/react';

function detectLanguage(code: string, source?: string): string {
  const paths = Array.from(code.matchAll(/^\/\/ ─── (.+?) ───$/gm), match => match[1]);
  const languages = new Set(paths.map(path => {
    const ext = path.split('.').pop()?.toLowerCase();
    if (ext === 'go') return 'go';
    if (ext === 'ts' || ext === 'tsx') return 'typescript';
    if (ext === 'js' || ext === 'jsx' || ext === 'mjs') return 'javascript';
    if (ext === 'json') return 'json';
    if (ext === 'css') return 'css';
    return 'plaintext';
  }).filter(language => language !== 'plaintext'));
  if (languages.size === 1) return [...languages][0];
  if (languages.has('typescript')) return 'typescript';
  if (languages.has('go')) return 'go';
  if (languages.has('javascript')) return 'javascript';
  return source === 'server' || source === 'direct' ? 'plaintext' : 'typescript';
}

export default function StudioCodeEditor({ code, source }: { code: string; source?: string }) {
  return (
    <Editor
      height="520px"
      language={detectLanguage(code, source)}
      value={code}
      theme="vs-dark"
      loading={<pre className="gw-code-body">{code}</pre>}
      options={{
        readOnly: true,
        domReadOnly: true,
        automaticLayout: true,
        minimap: { enabled: true },
        fontSize: 13,
        lineNumbers: 'on',
        folding: true,
        scrollBeyondLastLine: false,
        wordWrap: 'off',
        renderValidationDecorations: 'off',
        padding: { top: 12, bottom: 12 },
      }}
    />
  );
}
