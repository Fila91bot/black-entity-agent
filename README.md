# AI Gateway & Studio

[Brzo pokretanje i rješavanje problema](QUICKRUN.md)

> Platforma za izradu specijaliziranih AI agenata, razvojnih alata i programa s integriranim AI asistentima, namijenjenih jasno definiranim zadacima.

**Studio nije generator univerzalnog agenta koji radi sve.** Njegova je svrha izgraditi konkretan, funkcionalan softverski proizvod: agenta za određenu domenu, CLI alat, API servis, sigurnosni analizator ili aplikaciju s AI mogućnostima.

**Kvaliteta dobivenog koda izravno ovisi o kvaliteti opisa traženog proizvoda.** Precizno definirani cilj, funkcionalnosti, ograničenja i kriteriji prihvaćanja daju sustavu bolju osnovu za implementaciju i provjeru. Odabir snažnijeg modela ne može nadomjestiti nejasnu specifikaciju.

Cilj je skratiti put od ideje do funkcionalnog, testiranog softvera koji developer može pregledati, prilagoditi i dalje razvijati. Sustav ne jamči produkcijsku spremnost iz prvog pokušaja.

## 1. Pregled

Aplikacija ima dva odvojena načina rada:

| Način | Namjena | Izvršavanje |
| --- | --- | --- |
| Chat | Razgovor, analiza, programiranje i istraživanje | AI API preko OpenRoutera ili OpenAI-ja |
| Studio (Build) | Izrada stvarnih softverskih projekata | Go orchestrator na udaljenom serveru |

Chat vraća odgovore modela. Studio zapisuje stvarne datoteke, pokreće razvojne naredbe i provjerava generirani projekt.

### Primjeri prikladnih zadataka

- CLI agent za pomoć pri programiranju u Go-u, Next.js-u i Node.js-u.
- Sigurnosni analizator API ruta s izvještajem o nalazima.
- Generator konfiguracija s validacijom i testovima.
- Alat za analizu zauzeća diska s read-only načinom rada.
- Specijalizirani AI asistent za analizu logova.
- HTTP API, lokalni servis ili web aplikacija s jasno definiranim funkcijama.

AI nije obavezna komponenta svakog generiranog programa. Determinističke funkcije treba implementirati običnim kodom kada je to prikladnije.

## 2. Arhitektura

```text
Korisnik
   |
   v
Next.js / React (localhost:3000)
   |
   +-- Chat API ------------------> OpenRouter / OpenAI
   |                                + web, vrijeme, kalkulator
   |
   +-- Studio API
         |
         | SSH local port forwarding :8091
         v
       agent-dashboard (Go / systemd)
         |
         +-- pokretanje i status procesa
         +-- logovi i rezultati
         |
         v
       agent-orchestrator (Go)
         |
         +-- glavni LLM preko OpenRoutera
         +-- specijalizirani workeri prema potrebi
         +-- skills, plan i task board
         +-- alati za datoteke i naredbe
         +-- orchestrator/library/ (trajna biblioteka)
         +-- neovisna završna verifikacija
         |
         v
       workspace/project/
```

Frontend i izvršni sustav su odvojeni. Server izvršava razvojne zadatke, dok lokalna aplikacija upravlja zahtjevima i prikazuje napredak. Modeli se pozivaju preko udaljenog API-ja; nije potrebno lokalno učitavati njihove težine.

### Tehnologije

| Komponenta | Tehnologija |
| --- | --- |
| Web aplikacija | Next.js 16.1.2, React 19.2.3 |
| Tipovi i validacija | TypeScript 5, Zod 4 |
| AI integracija | Vercel AI SDK 6, OpenRouter, OpenAI |
| Sučelje | Tailwind CSS 4, React Markdown |
| Orchestrator i dashboard | Go |
| Veza prema serveru | SSH tunel, HTTP API na loopback adresi |

Verzije frontenda odgovaraju trenutnom package.json; stvarne instalirane verzije ovisnosti određuje lockfile.

## 3. Chat

Chat omogućuje odabir modela iz statičkog i dinamičkog kataloga. Odgovori se prikazuju streamingom preko Vercel AI SDK-a.

Ugrađeni alati:

- webSearch — web pretraživanje preko Tavilyja;
- getWeather — vremenski podaci preko Open-Meteoa;
- calculate — izračuni;
- getCurrentTime — trenutno vrijeme.

Podržani su privici poput slika, PDF-ova i tekstualnih datoteka. Podrška za slike, dokumente i tool calling ovisi o odabranom modelu. Sadržaj privitaka može biti poslan vanjskom AI pružatelju; ne prilažite tajne ili povjerljive podatke bez odgovarajućeg odobrenja.

Chat nije isti izvršni sustav kao Studio i ne pokreće njegov razvojni workflow.

## 4. Studio: modeli

Studio sadrži sedam serverskih opcija i direktni Nemotron kad je dostupan u katalogu OpenRoutera.

| Model | Namjena |
| --- | --- |
| NVIDIA Nemotron 3 Ultra 550B (Server) | Zadani model s orkestratorom |
| Nemotron 3 Ultra 550B (Direktno) | Isti besplatni model preko OpenRoutera, samo korisnički prompt, bez alata i provjera |
| DeepSeek V4.1 Flash 1017 | Ekonomičan, prethodno testiran model |
| DeepSeek V4.1 Flash 1214 | Novija opcija za svakodnevne i kompleksnije zadatke |
| GLM 5.3 Free | Besplatni glavni agent i workeri preko OpenRoutera (`z-ai/glm-5.3:free`), bez fallbacka |
| Meta Muse Glimmer 1.5 30B | Plaćeni model za programiranje i pozive alata preko OpenRoutera (`meta/muse-glimmer-1.5`) |
| Claude Sonnet 5.5 | Zahtjevniji razvojni zadaci |
| Claude Opus 5.5 | Složeni zadaci kod kojih je prihvatljiv veći trošak |

Direktna opcija vraća tekst modela s oznakom „neprovjereno”. Za nju se ne pokreće serverski zadatak i ne čisti se workspace. Lightning nije u Studio izborniku, ali ostaje u Chatu. Interna serverska lista dopuštenih modela može biti šira od UI kataloga.

DeepSeek 1017 i 1214 koriste GPT-OSS-120B kao model workera; GLM 5.3 Free koristi isti besplatni model za workere, ostali koriste DeepSeek 1017. Delegiranje nije obavezno za svaki zadatak. Glavni agent odgovara za integraciju i isporuku.

Serverski Nemotron Ultra ima dodatni profil prilagođen njegovu načinu rada. Osnovna pravila sigurnosti i završne verifikacije ostaju zajednička.

Cijene, dostupnost, limiti i stvarni kontekst ovise o pružatelju i mogu se promijeniti. Besplatni glavni model ne znači nužno besplatan cijeli zadatak jer workeri mogu koristiti plaćene modele.

## 5. Kako Studio izvršava zadatak

1. Korisnik opisuje proizvod, odabire specijalizaciju i model.
2. Next.js šalje cilj dashboardu. Dashboard pokreće orchestrator i odmah vraća odgovor.
3. Orkestrator priprema radni prostor. Auditor iz cilja izdvaja minimalne uvjete prije nego što glavni agent napiše README, arhitekturu i plan.
4. Nakon pripreme pregledava katalog trajne biblioteke i po potrebi uvozi relevantne komponente. Ako nema odgovarajućeg koda, nastavlja od nule.
5. Glavni agent implementira sam ili delegira neovisne cjeline workerima. Plan i zadaci služe očuvanju konteksta tijekom rada.
6. Agent koristi stvarne alate za zapisivanje, čitanje, pretraživanje i provjeru datoteka. Po potrebi provjerava dokumentaciju preko web pretrage.
7. Implementacija se integrira i testira. Neuspjesi se analiziraju i popravljaju unutar raspoloživog budžeta koraka.
8. Orchestrator pokreće završnu verifikaciju neovisno o tvrdnji modela da je završio. Nakon prolaza tehničkih provjera slijedi audit. Tek uz odobrenje auditora i prolaz svih provjera, uključujući lint ako postoji, orkestrator može spremiti komponente u biblioteku.
9. Frontend dohvaća rezultat i logove.

Frontend provjerava status svake četiri sekunde. Dugotrajan posao nije vezan uz trajanje jednog HTTP zahtjeva. Dashboard odbija novi zahtjev ako je postojeći agent aktivan.

### Skills

Operativne upute nalaze se na serveru u workspace/.skills:

- radni-tok-prije-isporuke — planiranje, odgovornost, implementacija, integracija i završni review;
- kvaliteta-i-sigurnost — validacija, zaštita tajni, izolirani testni podaci, stvarne tvrdnje i prijavljivanje neuspjeha.

Skills su upute modelu, a ne sami po sebi tehnički sigurnosni mehanizam. Tehnička ograničenja i završne provjere implementirani su u orchestratoru.

### Trajna biblioteka komponenti (Library)

Biblioteka je smještena u serverskom direktoriju `orchestrator/library/`, izvan workspacea. Nije arhiva cijelih projekata, baza razgovora ni vektorska baza. Služi ponovnoj uporabi izvornog koda iz projekata koji su prošli završne provjere, neovisno o odabranom modelu.

```text
orchestrator/library/
  catalog.json
  go/
  nodejs/
  nextjs/
  testovi/
    go/
    nodejs/
    nextjs/
```

Katalog sadrži relativne putanje komponenti. Kod se razvrstava prema tehnologiji i izvornom direktoriju komponente, uz identifikator izveden iz SHA-256 sadržaja. Ista komponenta na istoj putanji ne sprema se ponovno. Početni sadržaj čini 13 Go datoteka izdvojenih iz ponovno verificiranog AICoder projekta.

| Alat | Glavni agent | Worker |
| --- | --- | --- |
| library_cat | Čitanje kataloga i datoteka | Čitanje |
| library_grep | Pretraga teksta u odabranoj datoteci | Pretraga |
| library_import | Uvoz kopije u aktivni projekt | Nije dopušten |

Worker prijavljuje glavnom agentu potrebnu datoteku, funkciju i razlog. Uvoz ne prepisuje postojeće datoteke. Glavni agent mora imati spremljen plan i README prije pristupa biblioteci; pregled kataloga prije implementacije propisan je u uputama, ali nije zaseban obavezan izvršni checkpoint. Uvezeni kod prilagođava se arhitekturi i ponovno testira.

**Automatsko punjenje:** Go orchestrator sprema prihvatljive izvorne datoteke nakon redovnog uspješnog završnog reviewa, samo ako nijedan korak provjere nije pao (uključujući soft lint). Ne sprema README, generirane testove prepoznate prema nazivima i direktorijima, binarne datoteke ni uobičajene build direktorije i ovisnosti. Filtriranje mogućih tajni je heurističko. Prolaz provjere nije potvrda sigurnosti pojedine komponente. Datoteke veće od 256 KiB preskaču se pri automatskom uvozu u biblioteku.

**Testovi:** direktorij testovi/ namijenjen je ručno održavanim testnim predlošcima. Modeli mogu čitati originale, a glavni agent može uvesti kopiju u projekt. Automatsko punjenje ne dodaje generirane testove u tu mapu. Obavezne završne provjere ostaju nepromijenjene.

**Kapacitet:** zadani limit automatskog punjenja je 3 GB (3.000.000.000 bajtova), s upozorenjem na 80 % odnosno 2,4 GB. Pri nedostatku prostora unutar limita nove komponente koje ne stanu preskaču se; postojeće se ne brišu, a isporuka projekta nije blokirana. Limit se može konfigurirati serverskom varijablom `ORCH_LIBRARY_MAX_BYTES`. Nije OS disk quota i ne ograničava ručno kopiranje. Prati se logička veličina regularnih datoteka, uključujući katalog i ručno dodane testove, ne fizička zauzetost blokova diska.

Biblioteka je izvan čišćenja i redovnog build/test pregleda aktivnog projekta. Ograničenja pristupa provode se kroz AI alate; nisu potpuna OS izolacija od izvršavanih build skripti i testova. Stvarni učinak ponovne uporabe na brzinu i kvalitetu treba potvrditi kroz buduće zadatke.

### Identitet zadatka i ishod

Dashboard pokreće jedan zadatak odjednom. Vraća run_id i sprema trenutno stanje u run.json izvan radne mape. Studio veže provjere statusa i rezultat uz taj ID. Ako je počeo drugi zadatak, zahtjev za stari rezultat dobiva HTTP 409. Nema arhive starih projekata.

Ishod i provjera koda su zasebni. VERIFIED označava dovršen i provjeren projekt, VERIFICATION_FAILED neuspjeh provjere nakon popravaka, PROVIDER_ERROR nedostupnost modela, PARTIAL prekid odgovora, STEP_LIMIT potrošene korake i STARTUP_ERROR pogrešku pokretanja. RUNNING označava rad u tijeku. UNKNOWN znači da nema potvrđenog završetka. Studio prikazuje provjeru kao uspješnu, neuspješnu ili nepotvrđenu prema strukturiranom rezultatu, ne prema tekstu loga.

## 6. Završna verifikacija

Orchestrator traži Go i Node.js module unutar stabla generiranog projekta, uključujući podmodule.

| Provjera | Go | Node.js / Next.js |
| --- | --- | --- |
| Prepoznavanje modula | go.mod | package.json |
| Build | go build ./... | npm run build |
| Statička provjera | go vet ./... | npm run lint ako postoji |
| Formatiranje | gofmt | Prema skriptama projekta |
| Testovi | Obavezni TestFlow i TestFunctions | Obavezna npm test skripta |
| Dodatne provjere | CLI help i provjere funkcija gdje je primjenjivo | Prema projektu |
| Dokumentacija | Provjera referenciranih putanja | Provjera referenciranih putanja |

Node ovisnosti instaliraju se prije provjere. Node lint je trenutačno soft provjera: neuspjeh se bilježi, ali sam po sebi ne blokira prolaz. Ostale obavezne neuspješne provjere blokiraju uspješnu završnu verifikaciju.

Svaka Go izvršna datoteka mora na `--help` ispisati upute i završiti kodom 0 unutar tri sekunde iz prazne privremene mape. Za Go i Node agent dobiva uputu da testira tipičan primjer iz README-a kroz javni ulaz programa i provjeri rezultat koji korisnik dobiva.

Go TestFlow treba provjeriti glavni funkcionalni tok, a TestFunctions relevantne funkcije stvarnim tvrdnjama. Orkestrator povezuje izvršene Go testove s izvornim kodom i AST provjerom traži poziv implementacije i provjeru rezultata, uključujući lokalne pomoćne funkcije. To je heuristika koja može zahtijevati prilagodbu nestandardnih testova.

Ako nema prepoznatljivog Go ili Node modula, završna verifikacija ne prolazi. Ostali jezici mogu biti generirani, ali trenutačno nemaju jednaku ugrađenu završnu provjeru.

**Prolaz builda i testova nije dokaz potpune sigurnosti ili ispunjenja svih poslovnih zahtjeva.** Prije produkcije potreban je ljudski pregled, dodatni acceptance testovi i sigurnosna provjera prema stvarnom okruženju.

### Neovisna kontrola isporuke

Auditor objavljuje od jednog do četiri numerirana uvjeta, svaki do 25 riječi. Smije tražiti samo izričite zahtjeve korisnika i ono što je nužno za siguran i ispravan rad. Orkestrator i workeri pri svakom pozivu dobivaju iste uvjete i popis dopuštenih naredbi. Uređivanje radnih zadataka ne mijenja te dvije sekcije ploče.

Završni pregled obuhvaća izvorni cilj, kriterije, tekstualne izvore i izvještaj provjera. Auditor nema razvojne alate ni povijest razgovora. Orkestrator uspoređuje `run_id` i SHA-256 pregledanih izvora prije i nakon pregleda.

| Odluka | Posljedica |
| --- | --- |
| `APPROVED` | Uz prazan popis nalaza i nepromijenjene izvore dopušta isporuku. |
| `REJECTED` | Vraća konkretne nalaze na popravak u okviru postojećeg broja pokušaja. |
| `INCONCLUSIVE` | Zaustavlja isporuku. Razlog potraži u zapisima `[AUDITOR]`. |

Studio prikazuje uspjeh samo uz `VERIFIED` i `checks_passed=true`. Nepotpun ili nevaljan odgovor auditora blokira odobrenje. Ako početni kriteriji nisu dostupni, zadatak završava sa `STARTUP_ERROR`.

Auditor radi u zasebnom procesu pod istim OS računom. Koristi serverski `OPENROUTER_API_KEY` i model iz `AUDITOR_MODEL` (zadano `z-ai/glm-5.3:free`). Pregledani kod šalje se modelu. Filtri tajni su heuristički. Pregled preskače direktorije iz `skipDirName`. Više od 400 000 bajtova pregledanih datoteka, binarni sadržaj, simboličke poveznice ili prepoznate tajne mogu blokirati audit.

## 7. Sigurnosni model i granice

Orchestrator ograničava izravne naredbe modela pomoću allowliste. Dopuštene su određene Go, npm i npx naredbe, odabrane naredbe za pregled datoteka te ograničeni help/version pozivi vlastitih izvršnih datoteka.

Izravni sudo, proizvoljne shell naredbe, shell chaining i pipe operatori nisu dopušteni. Filter odbija određene opasne argumente, apsolutne putanje i traversal komponente. Datotečne operacije koriste zasebne alate.

Ovo nije potpuni OS sandbox. Buildovi, testovi, npm skripte i ovisnosti mogu izvršavati kod s ovlastima serverskog procesa. Zato:

- koristite namjenski serverski račun s minimalnim ovlastima;
- ne držite nepotrebne tajne u radnom prostoru;
- ne izlažite dashboard ili Studio API javnom internetu bez autentikacije, autorizacije i ograničenja zahtjeva;
- pregledajte generirani kod i ovisnosti prije korištenja nad stvarnim podacima.

SSH tunel štiti transport i omogućuje pristup loopback dashboardu, ali nije zamjena za aplikacijsku autentikaciju. Trenutna aplikacija nije dokumentirana kao izolirani multi-tenant servis.

## 8. Instalacija i pokretanje

### Preduvjeti

- Node.js kompatibilan s Next.js 16 (20.9 ili noviji), npm.
- OpenRouter API ključ za odgovarajuće modele.
- OpenAI ključ ako se koriste izravni OpenAI modeli.
- Za serverske opcije Studija potreban je pristup konfiguriranom Linux serveru s Go i Node/npm alatima, orchestratorom i dashboardom.
- SSH klijent i odobren pristup serveru.

### Lokalna aplikacija

U korijenu frontend repozitorija:

```bash
npm ci
npm run dev
```

Otvorite http://localhost:3000.

U lokalnoj datoteci .env.local postavite potrebne ključeve:

```dotenv
OPENROUTER_API_KEY=your_openrouter_key
OPENAI_API_KEY=your_openai_key
TAVILY_API_KEY=your_tavily_key
```

OpenAI i Tavily ključevi potrebni su samo za odgovarajuće integracije. Bez Tavily ključa kod pokušava pretraživanje bez autentikacije, čija dostupnost nije zajamčena. Ne commitajte stvarne ključeve.

### Server i SSH tunel

Na postojećem serveru dashboard radi kao systemd servis agent-dashboard, a orchestrator je izvršna datoteka agent-orchestrator u serverskom direktoriju aplikacije. Server mora imati vlastiti OPENROUTER_API_KEY u okruženju procesa; lokalni .env.local nije automatski prenesen.

Za povezivanje, u zasebnom terminalu:

```bash
ssh -N -L 8091:127.0.0.1:8091 agent@YOUR_SERVER_HOST
```

Zamijenite YOUR_SERVER_HOST stvarnom adresom servera. Tunel ostavite aktivnim tijekom rada Studija.

Provjera veze:

```bash
curl http://127.0.0.1:8091/api/status
```

Na serveru se status usluge može provjeriti naredbom:

```bash
systemctl status agent-dashboard
```

Ove upute pretpostavljaju već konfiguriran serverski backend. Izvorni kod servera je u `server/`. Pokretanje Next.js aplikacije ne instalira serverske servise.

### Provjera serverskog koda

Iz korijena repozitorija pokreni sljedeće naredbe. Izričit popis paketa izostavlja arhivirane komponente biblioteke koje ovise o izvornim projektima.

```bash
cd server
go test . ./dashboard ./internal/...
go vet . ./dashboard ./internal/...
go build -o /dev/null .
```

### Provjera frontenda

Pokreni iz korijena repozitorija.

```bash
npx tsc --noEmit
npm run lint
npm run build
npm run start
```

## 9. API i organizacija koda

| Frontend ruta | Namjena |
| --- | --- |
| /api/chat | Streaming razgovora i alati |
| /api/models | Katalog modela |
| POST /api/studio | Pokretanje zadatka |
| GET /api/studio/status?run_id=ID | Status i live log |
| GET /api/studio/result?run_id=ID | Generirane datoteke i završni log |

Zadatak se pokreće u Studiju. Stranica dashboarda služi samo za nadzor servera, agenta i zadnjih 40 redaka loga. Next.js na serveru šalje POST /api/run. Dashboard odbija izravne zahtjeve preglednika s oznakom Origin ili Sec-Fetch-Site, uključujući stare kartice. To nije provjera identiteta drugih API klijenata.

Dashboard izlaže /api/run, /api/status, /api/studio-context, /api/studio/files i /api/studio/log.

```text
Frontend:
  app/page.tsx
  app/api/chat/
  app/api/models/
  app/api/studio/
  components/
  hooks/
  lib/model-registry.ts
  lib/ai-clients.ts
  package.json

Server (odvojeni deployment):
  main.go
  auditor.go
  command_board.go
  workflow.go
  library.go
  library_test.go
  nemotron_profile.go
  dashboard/
  agent-orchestrator
  orchestrator/
    library/
      catalog.json
      go/
      nodejs/
      nextjs/
      testovi/
  workspace/
    .skills/
    project/
```

Odabir serverskog modela prenosi se oznakom ORCH_MODEL u zahtjevu. Orchestrator provjerava model prema vlastitoj listi. Zadani Studio model je server:nemotron. Direktni Nemotron koristi nvidia/nemotron-3-ultra-550b-a55b:free i lokalni OPENROUTER_API_KEY.

## 10. Rezultati i radni prostor

Studio prikazuje README, izvorni kod, status završne provjere i log. Testne datoteke odvojene su od glavnog prikaza koda; binarne i prevelike datoteke mogu biti izostavljene iz prikaza. Prikaz nije potpuni arhiv projekta.

Stvarni rezultat nalazi se u serverskom workspace/project direktoriju. Spremite cijeli projekt, uključujući testove i konfiguraciju, prije novog zadatka. Orchestrator zadano čisti radni prostor pri pokretanju novog zadatka. Serverska opcija KEEP_PROJECT=1 preskače to čišćenje; nije korisnička opcija u Studio izborniku.

Trenutni dashboard radi s jednim aktivnim zadatkom i zajedničkim radnim prostorom. Nije sustav za trajnu povijest više izoliranih projekata. Trajna biblioteka komponenti preživljava čišćenje, ali nije zamjena za arhiviranje cijelog projekta.

Ako provjera nije prošla ili u logu nema potvrde prolaza, rezultat tretirajte kao neprovjeren. Sama oznaka završetka procesa ne znači da je proizvod ispravan.

## 11. Kako napisati kvalitetan zahtjev

Dobar zahtjev opisuje što proizvod mora raditi, za koga, pod kojim uvjetima i kako se dokazuje da radi. Ne treba unaprijed diktirati svaku funkciju ili datoteku ako arhitektonska odluka nije važna.

### Predložak

```text
Naziv i svrha:
Kome je alat namijenjen i koji problem rješava?

Tehnologija:
Obavezni jezik/framework ili prepusti izbor agentu.

Funkcionalnosti:
- Obavezna funkcija 1
- Obavezna funkcija 2

Ulazi i izlazi:
Koje podatke prima, što vraća i u kojem formatu?

Sigurnost i ograničenja:
Što smije čitati, mijenjati ili izvršavati?
Kako se čuvaju tajne? Što je izvan opsega?

Kriteriji prihvaćanja:
Kako konkretno dokazati da svaka ključna funkcija radi?

Testiranje i dokumentacija:
Glavni tok, funkcije, rubni slučajevi, README i primjer pokretanja.
```

### Primjer: coding i security agent

```text
Napravi CLI AI asistenta za Go, Next.js i Node.js.

- Prepoznaj tehnologiju projekta i analiziraj relevantan kod.
- Objasni kod i predloži konkretne popravke.
- Izradi sigurnosni pregled koji radi i bez LLM-a.
- Prikaži nalaz s datotekom, retkom, ozbiljnošću i popravkom.
- Koristi konfigurabilan OpenAI-compatible API.
- Ključ učitaj iz environmenta.
- Ne šalji tajne modelu i ne mijenjaj kod bez odobrenja.
- Razlikuj heurističke nalaze od potvrđenih ranjivosti.
- Testiraj sva tri stacka na kontroliranim primjerima.
- Koristi mock LLM za testove bez stvarnih API troškova.
- Isporuči README, CLI help i funkcionalne testove.
```

Ovaj primjer definira željeni proizvod, ne tvrdi da je takav proizvod već isporučen ili potpuno provjeren.

## 12. Ograničenja i rješavanje problema

| Problem | Provjera |
| --- | --- |
| Studio ne može pokrenuti zadatak | SSH tunel, dashboard servis i port 8091 |
| Server je zauzet | Pričekajte završetak aktivnog zadatka |
| Model ne odgovara | API ključ, kredit, dostupnost i rate limit pružatelja |
| Build ili test nije prošao | Pregledajte završni log i konkretne greške |
| Nedostaje dio prikazanog koda | Pregledajte puni serverski projekt, ne samo UI |
| Biblioteka ne prima nove komponente | Završni review, soft lint, limit kapaciteta i [LIBRARY] poruke u logu |
| Rezultat odstupa od zahtjeva | Precizirajte kriterije prihvaćanja i ograničenja |

Trajanje i trošak ovise o složenosti zadatka, modelu, broju poziva, workerima, ovisnostima i popravcima. Ne postoji zajamčeno vrijeme izvršavanja ni postotak točnosti.

## 13. Razvojna filozofija

- Jasna namjera prije implementacije.
- Arhitektura i sigurnost prije nepotrebnih funkcionalnosti.
- Deterministički kod gdje AI nije potreban.
- Delegiranje kada donosi korist, a ne radi samog delegiranja.
- Stvarni build i testovi umjesto tvrdnji modela.
- Transparentno prijavljivanje neuspjeha i ograničenja.
- Ponovna uporaba provjerenih komponenti uz novu provjeru u kontekstu projekta.
- Developer zadržava odgovornost za konačnu isporuku.

AI Gateway & Studio služi ubrzanju razvoja specijaliziranih softverskih proizvoda. Vrijednost sustava mjeri se kvalitetom stvarnog rezultata i količinom rada koju developer više ne mora obaviti ručno.
