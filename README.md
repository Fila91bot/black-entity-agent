# AI Gateway & Studio

Next.js aplikacija koja radi dvije stvari:

1. **Chat** — razgovor s više AI modela (OpenRouter + OpenAI) kroz jedno sučelje, s ugrađenim alatima (vrijeme, kalkulator, točno vrijeme) i podrškom za privitke (slike/dokumenti).
2. **Build (Studio)** — opišeš što trebaš, a sustav na udaljenom serveru stvarno **napiše, builda, testira i isporuči** gotov projekt (ne samo tekstualni prijedlog koda).

---

## Arhitektura

```
┌─────────────────────┐        SSH tunel         ┌──────────────────────────────┐
│  Next.js app         │  127.0.0.1:8091  ───────▶│  agent-dashboard (systemd)    │
│  (localhost:3000)    │◀──────────────────────────│  na serveru black-entity-agent│
│                       │                           │  (2.29.208.74)                │
│  /api/chat            │                           │                                │
│  /api/studio          │──POST /api/run───────────▶│  pokreće agent-orchestrator    │
│  /api/studio/status   │◀─GET  /api/status─────────│  (Go, stdlib-only)             │
│  /api/studio/result   │◀─GET  /api/studio/files───│                                │
└─────────────────────┘        /api/studio/log      └──────────────────────────────┘
```

- **Next.js app** — frontend (Build/Chat tabovi) + API rute koje su samo tanki proxy prema serveru (za Build dio) ili direktno zovu OpenRouter/OpenAI (za Chat).
- **agent-dashboard** — trajna pozadinska usluga (systemd) na serveru, drži status zadatka, log i generirane datoteke, izlaže ih preko malog HTTP API-ja na `127.0.0.1:8091`.
- **agent-orchestrator** — pravi "radnik": Go program koji za zadani cilj vodi cijelu petlju (poziv modela → alat → rezultat → sljedeći korak), piše stvarne datoteke na disk, pokreće prave build/test/lint naredbe i **ne javlja "gotovo" dok neovisna završna provjera stvarno ne prođe**.

---

## Kako radi Chat tab

1. Korisnik odabere model (OpenRouter ili OpenAI) preko `ModelSelector`-a.
2. Poruka ide na `/api/chat` (Vercel AI SDK `streamText`), koji:
   - odabire pravog klijenta (`resolveModel`) — OpenRouter ako je model `provider/model` format, inače OpenAI,
   - ima četiri ugrađena alata: `webSearch` (Tavily, model ga sam pozove kad pitanje traži svježe podatke), `getWeather` (Open-Meteo), `calculate`, `getCurrentTime`,
   - privitke koji nisu slika ili PDF (.ts, .go, .json...) pretvara u običan tekst prije slanja modelu,
   - stream-a odgovor natrag u sučelje token po token.
3. Privici (slike, PDF, kod) idu kroz `sendMessage` kao `FileList`; slike se prikazuju inline, ostalo kao link za preuzimanje.

## Kako radi Build (Studio) tab

1. Korisnik upiše zahtjev ("Trebam agenta za X") i odabere domenu.
2. `POST /api/studio`:
   - ako je odabran server model (zadano) → **ne čeka**, nego samo pozove `/api/run` na dashboardu i odmah vrati `{ mode: 'async' }`. Pravi posao traje i do sat vremena.
   - ako je odabran drugi (brzi, generateObject) model → sinkrono generira jedan gotov route-handler fajl kao prijedlog (bez stvarnog izvršavanja na serveru).
3. Dok orchestrator radi, frontend svake 4 sekunde polla `/api/studio/status` — dobiva `running: true/false` i zadnjih 14 redaka live loga (prikazano u sučelju).
4. Kad `running` postane `false`, frontend zove `/api/studio/result`, koji:
   - dohvati sve datoteke koje je orchestrator stvarno napisao (`/api/studio/files`) i cijeli log (`/api/studio/log`),
   - izdvoji `README.md` posebno, **izbaci test-datoteke i README iz prikaza izvornog koda**,
   - iz loga prepozna je li završna verifikacija prošla (`Finalna verifikacija: PROŠLA` / `NIJE PROŠLA`) i to jasno označi u sučelju.
5. Rezultat se prikazuje kao: README.md gore, čist izvorni kod ispod (naziv polja govori koliko je datoteka), i sklopivi puni log na dnu.

## Orchestrator (server) — sigurnosni model

Orchestrator smije izvršavati samo bijelu listu naredbi: `go` (`build`, `test`, `vet`, `fmt`, `list`, `mod tidy/download/verify`), `gofmt`, `npm`/`npx` (fiksni popis), `mkdir -p`, `ls/cat/grep/wc/find/echo`, te **svoj vlastiti, upravo izgrađeni binarni fajl unutar workspacea** (za funkcionalno testiranje, ne samo build/vet). Svaka naredba prolazi i kroz opći filter koji odbija shell-meta znakove (`;&|`$><`), apsolutne putanje i `..` traversal. Brisanje datoteka ide kroz zaseban `delete_file` alat.

Prije nego što prihvati "gotovo", orchestrator pokreće `runVerification()` koja **sama, neovisno o modelu**, pronađe sve Go/Node module u projektu (ne samo root) i pokrene prave build/test/vet/lint naredbe nad svakim — rezultat te provjere je ono što se stvarno pokazuje korisniku, ne tvrdnja modela.

## Pokretanje

```bash
npm install
npm run dev
```

Potrebne env varijable (`.env.local`):
```
OPENROUTER_API_KEY=...
OPENAI_API_KEY=...        # opcionalno, fallback za Chat
TAVILY_API_KEY=tvly-...   # opcionalno, web pretraga u Chatu (bez njega radi keyless, s nižim limitom)
```

Za Build tab mora biti otvoren SSH tunel prema serveru:
```bash
ssh -L 8091:localhost:8091 -N -f agent@<IP-adresa-servera>
```

## Modeli

- **Chat**: bilo koji model iz kataloga (`/api/models` mergira statički registar s uživo dohvaćenim OpenRouter popisom).
- **Build**: zadano `nvidia/nemotron-3-ultra-550b-a55b:free` preko pravog server orchestratora. Drugi modeli rade samo brzi sinkroni prijedlog koda (bez stvarnog izvršavanja/provjere).

## Predložak zadatka za Studio (Build)

> **Važno:** Studio je namijenjen gradnji **specijaliziranih agenata za određeno područje rada** (npr. code review za Go, generator API handlera), a ne općenitih "radi sve" agenata.
> **Kvaliteta outputa ovisi o kvaliteti inputa:** što je zadatak precizniji (cilj, kriteriji, testovi, što ne želiš), to je rezultat bolji.

Za bolje rezultate zadatak agentu piši po ovom predlošku:

```
Cilj:
[što agent radi]

Tehnologija:
[Go / Node.js / Python]

Obavezne komponente:
- ...

Alati koje mora koristiti:
- ...

Acceptance kriteriji:
- ...

Testiranje:
- unit test za svaku funkciju/pravilo
- ...

Što NE želim:
- ...
```
