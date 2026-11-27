# 🚀 AI Gateway & AI Agent Studio (NVIDIA Nemotron Edition)

> **Moderna, unificirana platforma za pokretanje AI modela i automatsku orkestraciju specijaliziranih softverskih agenata pomoću NVIDIA Nemotron 3 Ultra (550B) modela.**

Izgrađeno prema najnovijim Vercel AI SDK v6 standardima, Next.js 16 (Turbopack) arhitekturi i povezano s poslužiteljem `black-entity-agent`.

---

## 📑 Sadržaj
1. [Pregled i Svrha](#-pregled-i-svrha)
2. [Glavne Značajke](#-glavne-značajke)
3. [Arhitektura Sustava](#-arhitektura-sustava)
4. [Dva Glavna Načina Rada](#-dva-glavna-načina-rada)
   - [⚡ AI Agent Studio](#1--ai-agent-studio-kreator-specijaliziranih-agenata)
   - [💬 Chat Gateway](#2--chat-gateway)
5. [Podržani Modeli i Cijene](#-podržani-modeli-i-cijene)
6. [Ugrađeni Besplatni Alati](#-ugrađeni-besplatni-alati-tools)
7. [Povezivanje s Poslužiteljem `black-entity-agent`](#-povezivanje-s-poslužiteljem-black-entity-agent)
8. [Instalacija i Pokretanje](#-instalacija-i-pokretanje)
9. [Struktura Projekta](#-struktura-projekta)
10. [Licenca](#-licenca)

---

## 🎯 Pregled i Svrha

Većina današnjih AI aplikacija pati od dva velika problema:
1. **Ovisnost o jednom pružatelju usluga (*Vendor Lock-in*)** — čvrsto su vezane za skupe, zatvorene API-je (npr. samo OpenAI).
2. **Generički chatboti umjesto specijaliziranih alata** — opći modeli daju preširoke odgovore i nemaju stroga pravila za programiranje.

**AI Gateway & Studio rješava oba problema:**
- Djeluje kao **Gateway** koji omogućuje besplatno i ultra-jeftino korištenje vodećih modela (NVIDIA Nemotron, Google Gemini, Meta Llama, DeepSeek, OpenAI).
- Djeluje kao **AI Studio** u kojem **NVIDIA Nemotron 3 Ultra (550B)** djeluje kao Glavni Arhitekt koji po narudžbi programira **isključivo specijalizirane agente** (s ugrađenim ulogama *architect*, *coder*, *reviewer*, *tester*) i gotovim TypeScript/Zod alatima.

---

## ✨ Glavne Značajke

- ✦ **NVIDIA Nemotron 3 Ultra (550B):** Glavni vodeći model za kodiranje i orkestraciju — 100% besplatan preko OpenRoutera.
- ✦ **AI Agent Studio:** Unesite opis zadatka, a sustav generira:
  - Strogi **System Prompt** s pravilima i prihvatnim kriterijima.
  - **Specijalizirane AI alate** sa Zod shemama.
  - **Gotov produkcijski Next.js kod** spreman za kopiranje u projekt.
  - **Gumb za instantno testiranje** generiranog agenta u chatu.
- ✦ **Bez plaćenih API ključeva za alate:** Ugrađeni servisi za vremensku prognozu (Open-Meteo), kalkulator i točno vrijeme rade potpuno besplatno bez ikakve registracije.
- ✦ **HTTP Streaming u stvarnom vremenu:** Riječi i koraci izvršavanja alata ispisuju se trenutno bez kašnjenja.
- ✦ **Multi-Step Tool Execution (`stepCountIs: 5`):** Model samostalno poziva alate, čita rezultate i koristi ih za konačni zaključak.
- ✦ **Server Bridge:** Izravna podrška za SSH tunel i rad s Go orkestratorom na poslužitelju `black-entity-agent` (`2.29.208.74`).

---

## 🏗️ Arhitektura Sustava

```text
                                  ┌──────────────────────────────────────────────┐
                                  │           KORISNIČKO SUČELJE (UI)            │
                                  │   (Next.js 16 + Tailwind CSS v4 + React 19)  │
                                  └───────────────┬──────────────────────────────┘
                                                  │
                         ┌────────────────────────┴────────────────────────┐
                         ▼                                                 ▼
          ┌─────────────────────────────┐                   ┌─────────────────────────────┐
          │     /api/studio             │                   │     /api/chat (/api/ai)     │
          │  (Agent Studio Handler)     │                   │  (Chat Streaming Gateway)   │
          └──────────────┬──────────────┘                   └──────────────┬──────────────┘
                         │                                                 │
                         ▼                                                 ▼
          ┌─────────────────────────────┐                   ┌─────────────────────────────┐
          │   NVIDIA Nemotron 3 Ultra   │                   │    Multi-Model Gateway      │
          │   (Glavni Arhitekt koda)    │                   │ • Nemotron 3 Ultra (550B)   │
          │ • Generira System Prompte   │                   │ • Gemini 2.0 Flash          │
          │ • Kreira Zod alate          │                   │ • Llama 3.3 70B             │
          │ • Piše Next.js kod          │                   │ • DeepSeek V3 / GPT-4o Mini │
          └─────────────────────────────┘                   └──────────────┬──────────────┘
                                                                           │
                                                            ┌──────────────┴──────────────┐
                                                            ▼                             ▼
                                                     [ Besplatni Alati ]         [ Server Bridge ]
                                                     • Open-Meteo prognoza       • black-entity-agent
                                                     • Siguran kalkulator        • agent@2.29.208.74
                                                     • Točno lokalno vrijeme     • Port 8000 tunel
```

---

## 🎛️ Dva Glavna Načina Rada

### 1. ⚡ AI Agent Studio (Kreator Specijaliziranih Agenata)
Namijenjeno programerima koji žele brzo dobiti specijaliziranog agenta za svoj projekt.

1. Otvorite tab **"⚡ AI Agent Studio"**.
2. Upišite opis agenta (ili odaberite jedan od brzih predložaka: *SQL Optimizer*, *Next.js Auditor*, *Go Concurrency Expert*).
3. Kliknite **"Generiraj Specijaliziranog Agenta"**.
4. Nemotron 3 Ultra će osmisliti:
   - **Naziv i ulogu agenta** (npr. *Database Performance Engineer*).
   - **System Prompt** s strogim ograničenjima i pravilima.
   - **AI Alate (Tools)** sa Zod shemama.
   - **Gotov Next.js TypeScript kod** koji možete preuzeti na gumb **"Kopiraj Kod"**.
   - **Testiraj u Chatu** gumb za trenutno isprobavanje u istom prozoru.

### 2. 💬 Chat Gateway
Namijenjeno brzom testiranju modela i interaktivnom razgovoru.

- Odaberite željeni model iz padajućeg izbornika u zaglavlju.
- Model automatski poziva dostupne alate kad ga pitate za prognozu vremena, matematički račun ili točno vrijeme.
- Podržava prekidanje generiranja na gumb **"Prekini"**.

---

## 🤖 Podržani Modeli i Cijene

| Model | Dobavljač | Specijalizacija | Cijena |
| :--- | :--- | :--- | :--- |
| **NVIDIA Nemotron 3 Ultra (550B)** | OpenRouter | **Glavni Arhitekt • Kodiranje & Orkestracija** | **100% Besplatno** |
| **Google Gemini 2.0 Flash** | OpenRouter | Ekstremno brz, multimodalni upiti | **100% Besplatno** |
| **Meta Llama 3.3 70B** | OpenRouter | Vrhunski open-source jezični model | **100% Besplatno** |
| **DeepSeek V3** | OpenRouter | Vrhunsko logičko zaključivanje | Ultra jeftino (~$0.14 / 1M) |
| **OpenAI GPT-4o Mini** | OpenAI | Standardni pouzdani OpenAI model | Ultra jeftino (~$0.15 / 1M) |

---

## 🛠️ Ugrađeni Besplatni Alati (Tools)

Aplikacija **ne koristi** plaćene API servise (poput Brave Searcha koji je uklonjen):
1. **`getWeather`** — Koristi besplatni otvoreni servis [Open-Meteo](https://open-meteo.com/). Dohvaća temperaturu, vlagu i vjetar za bilo koji grad na svijetu bez ikakve registracije ili API ključa.
2. **`calculate`** — Matematički kalkulator za sigurno i točno računanje formula, postotaka i potencija.
3. **`getCurrentTime`** — Vraća točan datum, dan u tjednu, sat i vremensku zonu.

---

## 🖥️ Povezivanje s Poslužiteljem `black-entity-agent`

Vaš poslužitelj na adresi **`2.29.208.74`** udomljuje Go orkestracijski sustav (`/home/agent/agent-app`).

SSH pristup je konfiguriran bez zaporke:
```bash
ssh agent@2.29.208.74
```

Ako na poslužitelju pokrenete lokalni servis na portu 8000, možete ga povezati s ovom aplikacijom putem SSH tunela:
```bash
ssh -L 8000:localhost:8000 -N -f agent@2.29.208.74
```

---

## ⚙️ Instalacija i Pokretanje

### Preduvjeti
- **Node.js**: v18+ (preporučeno v20 ili v22)
- **npm** ili **pnpm**

### 1. Provjera konfiguracije (`.env.local`)
Datoteka `.env.local` u korijenu projekta sadrži API ključeve:
```env
OPENROUTER_API_KEY=sk-or-v1-...
OPENAI_API_KEY=sk-proj-...
```

### 2. Pokretanje razvojnog poslužitelja
```bash
cd /home/garuda/go/ai-gateway
npm run dev
```

Otvorite u pregledniku: **[http://localhost:3000](http://localhost:3000)**

### 3. Produkcijski build
```bash
npm run build
npm run start
```

---

## 📂 Struktura Projekta

```text
ai-gateway/
├── app/
│   ├── api/
│   │   ├── chat/
│   │   │   └── route.ts       # Glavni streaming endpoint za chat i alate
│   │   ├── ai/
│   │   │   └── route.ts       # Alias kompatibilnost s postojećim rutama
│   │   └── studio/
│   │       └── route.ts       # Endpoint za orkestraciju agenata (Nemotron 3 Ultra)
│   ├── favicon.ico
│   ├── globals.css            # Tailwind CSS v4 konfiguracija
│   ├── layout.tsx             # Root layout s fontovima
│   └── page.tsx               # Glavno sučelje (AI Studio + Chat Gateway)
├── .env.local                 # Privatni API ključevi (nije u git-u)
├── GEMINI.md                  # Status i zabilješke o napretku
├── QUICKRUN.md                # Brzi vodič za pokretanje u 3 koraka
├── next.config.ts             # Next.js konfiguracija
├── package.json               # Popis paketa i ovisnosti
└── tsconfig.json              # TypeScript postavke
```

---

## 📄 Licenca
Ovaj projekt je namijenjen za internu upotrebu i razvoj specijaliziranih AI agenata.
