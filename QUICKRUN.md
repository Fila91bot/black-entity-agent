# Brzo pokretanje AI Gatewaya i Studija

Upute pretpostavljaju da je serverski dio već instaliran. Za arhitekturu i provjere vidi [README](README.md).

## 1. Prva priprema

U korijenu projekta uz instaliran Node.js i npm pokreni `npm ci`. Ponovi nakon promjene datoteke `package-lock.json`.

U lokalni `.env.local` upiši `OPENROUTER_API_KEY` za OpenRouter, `OPENAI_API_KEY` za izravni OpenAI pristup i `TAVILY_API_KEY` ako koristiš Tavily. Ključeve drži izvan Gita.

Serverski Studio koristi vlastiti `OPENROUTER_API_KEY` na serveru. Auditor se pokreće automatski. Zadani model je `z-ai/glm-5.3:free`, a operater ga može promijeniti preko `AUDITOR_MODEL` u okruženju serverskog procesa.

## 2. Pokretanje

Za Chat i izravni Nemotron možeš preskočiti tunel. Za serverski Studio u prvom terminalu zamijeni `YOUR_SERVER_HOST` adresom servera. Ako tunel već radi, samo provjeri status.

```bash
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8091:127.0.0.1:8091 agent@YOUR_SERVER_HOST
```

Ostavi prvi terminal otvoren. U drugom terminalu provjeri vraća li dashboard JSON.

```bash
curl -fsS http://127.0.0.1:8091/api/status
```

Iz korijena projekta pokreni `npm run dev` i otvori [lokalnu aplikaciju](http://localhost:3000). Za zaustavljanje koristi Ctrl+C u odgovarajućem terminalu.

### Jednom naredbom

Umjesto gornja dva koraka (tunel + `npm run dev`) možeš koristiti `start.sh`: on sam provjeri je li tunel već otvoren, po potrebi ga otvori, i onda pokrene `npm run dev`.

Priprema (jednom): u `.env.local` dodaj `SSH_TUNNEL_HOST=korisnik@adresa_servera` (zamijeni stvarnom adresom), zatim `chmod +x start.sh`.

Odsad pokrećeš aplikaciju sa:

```bash
./start.sh
```

ili `npm run dev:all`.

## 3. Prvi zadatak

**Prije novog zadatka spremi prethodni projekt.** Server zadano čisti radni prostor pri pokretanju.

U Studiju odaberi serverski model i opiši ulaze, očekivani rezultat i ograničenja. Na ploči se uz dopuštene naredbe pojavljuju najviše četiri kriterija. Nakon tehničkih provjera auditor pregledava kod. Potvrđena isporuka ima `VERIFIED` i `checks_passed=true`. Izravni Nemotron vraća neprovjeren tekst.

## 4. Ako zapne

| Simptom | Što provjeriti |
| --- | --- |
| Nema odgovora na portu 8091 | Provjeri prvi terminal i na serveru izvrši `systemctl status agent-dashboard`. |
| HTTP 409 | Pri pokretanju provjeri radi li drugi zadatak. Pri dohvaćanju usporedi `run_id` i provjeri je li rezultat spreman. |
| `PROVIDER_ERROR` ili `STARTUP_ERROR` | Pročitaj zadnju grešku. Provjeri serverski ključ, dostupnost odabranog modela i modela auditora. |
| `REJECTED` | Pogledaj nalaze auditora i preostale pokušaje popravka. |
| `INCONCLUSIVE` ili `VERIFICATION_FAILED` | Pregledaj zapis provjera i retke `[AUDITOR]`. Sačuvaj datoteke prije ponavljanja zadatka. |
