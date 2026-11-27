# ⚡ QUICKRUN — Brzi Vodič za Pokretanje

Pokrenite **AI Gateway & AI Agent Studio** u 3 jednostavna koraka!

---

### Korak 1: Pozicionirajte se u direktorij projekta

Otvorite terminal i pokrenite:

```bash
cd /home/garuda/go/ai-gateway
```

---

### Korak 2: Pokrenite aplikaciju

```bash
npm run dev
```

Nakon pokretanja vidjet ćete poruku:
```text
▲ Next.js 16.1.2 (Turbopack)
- Local:        http://localhost:3000
- Environments: .env.local
```

---

### Korak 3: Otvorite preglednik

Otvorite poveznicu: **[http://localhost:3000](http://localhost:3000)**

---

### Što odmah isprobati?

#### A. Isprobajte ⚡ AI Agent Studio (Kreator Specijaliziranih Agenata)
1. U zaglavlju kliknite na tab **"⚡ AI Agent Studio"**.
2. Kliknite na jedan od brzih predložaka:
   - `🔍 SQL Optimizer`
   - `🛡️ Next.js Auditor`
   - `🚀 Go Concurrency Expert`
3. Kliknite gumb **"⚡ Generiraj Specijaliziranog Agenta"**.
4. Za nekoliko sekundi **NVIDIA Nemotron 3 Ultra** će generirati:
   - Službenu ulogu i definiciju agenta.
   - Strogi System Prompt s pravilima rada.
   - Gotove alate s Zod shemama.
   - Kompletan Next.js kod spreman za kopiranje na gumb **"📋 Kopiraj Kod"**.
5. Kliknite **"💬 Testiraj u Chatu →"** kako biste agenta odmah isprobali uživo!

#### B. Isprobajte 💬 Chat Gateway s besplatnim alatima
1. Kliknite na tab **"💬 Chat Gateway"**.
2. Odaberite model iz padajućeg izbornika (npr. **NVIDIA Nemotron 3 Ultra (550B)** ili **Gemini 2.0 Flash**).
3. Kliknite na neki od brzih upita:
   - *🌦️ Kakvo je vrijeme danas u Zagrebu?* (testira besplatni Open-Meteo alat uživo)
   - *🔢 Izračunaj 18% od 3450 podijeljeno s 4* (testira kalkulator)
   - *⏰ Koji je točan sat i datum u Hrvatskoj?* (testira točno vrijeme)

---

### (Opcionalno) Spajanje na poslužitelj `black-entity-agent`

Za otvaranje SSH tunela prema poslužitelju:
```bash
ssh -L 8000:localhost:8000 -N -f agent@2.29.208.74
```

Za izravan ulazak u terminal poslužitelja:
```bash
ssh agent@2.29.208.74
```

---

### Provjera ispravnosti koda (Build & Typecheck)

Ako ikad želite provjeriti prolazi li kod bez grešaka:
```bash
npx tsc --noEmit    # Provjera TypeScript tipova (mora biti 0 grešaka)
npm run build       # Produkcijski build aplikacije
```
