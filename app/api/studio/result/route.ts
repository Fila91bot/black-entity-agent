const DASHBOARD_BASE = 'http://127.0.0.1:8091';

interface ServerFile {
  path: string;
  content: string;
}

async function dashboardFetch(path: string, timeoutMs = 10000) {
  return fetch(`${DASHBOARD_BASE}${path}`, { signal: AbortSignal.timeout(timeoutMs) });
}

async function fetchResultFiles(): Promise<ServerFile[]> {
  const res = await dashboardFetch('/api/studio/files', 15000);
  if (!res.ok) return [];
  const data = await res.json();
  return Array.isArray(data?.files) ? data.files : [];
}

async function fetchResultLog(): Promise<string> {
  try {
    const res = await dashboardFetch('/api/studio/log', 10000);
    if (!res.ok) return '';
    const data = await res.json();
    return typeof data?.log === 'string' ? data.log : '';
  } catch {
    return '';
  }
}

// Najveća datoteka koju još prikazujemo kao kod (veće su gotovo uvijek
// generirani/lock/build sadržaj, a ne kod koji je korisniku zanimljiv).
const MAX_DISPLAY_FILE_CHARS = 200_000;

// isBinaryContent: binarke (npr. izgrađeni Go program nakon "go build -o x")
// prije su se prikazivale kao "izvorni kod" pun nečitljivih znakova (ELF...).
// Prepoznajemo ih po NUL znaku, po zamjenskom znaku (bajtovi koji nisu
// ispravan UTF-8) ili po ELF potpisu (Linux program) na početku.
function isBinaryContent(content: string): boolean {
  if (content.startsWith('\u007fELF')) return true;
  const sample = content.slice(0, 8000);
  return sample.includes('\u0000') || sample.includes('\uFFFD');
}

// Testne datoteke: Go (_test.go), JS/TS (.test.ts, .spec.ts) i datoteke u
// mapama test/, tests/, __tests__/. Prije je bilo dovoljno da ime SADRŽI
// "test", pa su nestajale i datoteke poput latest.go ili contest.ts.
function isTestFile(path: string): boolean {
  const lower = path.toLowerCase();
  return (
    /_test\.[a-z0-9]+$/.test(lower) ||
    /\.(test|spec)\.[a-z0-9]+$/.test(lower) ||
    /(^|\/)(test|tests|__tests__)\//.test(lower)
  );
}

function buildAgentResultFromFiles(allFiles: ServerFile[], log: string) {
  const skippedFiles: string[] = [];
  const files = allFiles.filter((f) => {
    const content = typeof f.content === 'string' ? f.content : '';
    if (isBinaryContent(content)) {
      skippedFiles.push(`${f.path} (binarna datoteka)`);
      return false;
    }
    if (content.length > MAX_DISPLAY_FILE_CHARS) {
      skippedFiles.push(`${f.path} (prevelika za prikaz)`);
      return false;
    }
    return true;
  });

  const readme = files.find((f) => f.path.toLowerCase() === 'readme.md');
  const testFiles = files.filter((f) => isTestFile(f.path));

  // fullCode sadrži SAMO stvarni izvorni kod — bez README-a (prikazan zasebno
  // gore) i bez test datoteka (korisnika ne zanimaju u finalnom prikazu)
  const codeFiles = files.filter((f) => f !== readme && !testFiles.includes(f));

  const skippedNote =
    skippedFiles.length > 0 ? `\n\n// (Nije prikazano: ${skippedFiles.join(', ')})` : '';

  const fullCode =
    codeFiles.length > 0
      ? codeFiles.map((f) => `// ─── ${f.path} ───\n\n${f.content}`).join('\n\n') + skippedNote
      : '(Orchestrator nije zapisao nijednu izvornu datoteku osim README-a/testova — provjeri log ispod.)';

  const verificationPassed = /Finalna verifikacija: PROŠLA/.test(log);
  const verificationFailed = /Finalna verifikacija: NIJE PROŠLA/.test(log) || /NIJE PROŠAO FINALNU VERIFIKACIJU/.test(log);

  let tagline: string;
  if (verificationFailed) {
    tagline = '⚠️ Finalna build/test provjera NIJE prošla - pogledaj log za detalje prije korištenja ovog koda.';
  } else if (verificationPassed) {
    tagline = (readme?.content || '').split('\n').find((l) => l.trim().length > 0) || 'Agent generiran i provjeren na serveru.';
  } else {
    tagline = (readme?.content || '').split('\n').find((l) => l.trim().length > 0) || 'Agent generiran na serveru.';
  }

  return {
    agentName: files.length > 0 ? 'Generirani agent' : 'Nepoznato',
    role: 'Specijalizirani agent (generiran na serveru)',
    tagline: tagline.slice(0, 220),
    systemPrompt: readme?.content || '(Nema README.md - vidi fullCode ispod.)',
    tools: [] as Array<{ name: string; description: string; zodSchemaCode: string; implementationSnippet: string }>,
    samplePrompts:
      testFiles.length > 0
        ? testFiles.map((f) => `Pokreni testove iz ${f.path}`)
        : ['Pregledaj generirani kod i isprobaj ga u svom projektu.'],
    fullCode,
    fileCount: codeFiles.length,
    source: 'server' as const,
    verificationPassed,
    verificationFailed,
    log,
  };
}

export async function GET() {
  try {
    const [files, log] = await Promise.all([fetchResultFiles(), fetchResultLog()]);

    if (files.length === 0) {
      return new Response(
        JSON.stringify({
          error: 'Orchestrator nije zapisao nijednu datoteku u workspace/project.',
          log,
        }),
        { status: 404, headers: { 'Content-Type': 'application/json' } }
      );
    }

    const result = buildAgentResultFromFiles(files, log);
    return new Response(JSON.stringify(result), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e);
    return new Response(JSON.stringify({ error: 'Ne mogu dohvatiti rezultat sa servera: ' + message }), {
      status: 502,
      headers: { 'Content-Type': 'application/json' },
    });
  }
}
