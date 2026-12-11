---
name: radni-tok-prije-isporuke
description: Obavezan redoslijed rada za svaki zadatak koji rezultira novim kodom ili agentom. Koristi UVIJEK prije pisanja koda.
---

# Radni tok prije isporuke

## Opseg (provjeri PRIJE prvog write_file)
0. Generiraj TOČNO ono što je zadatak tražio — ništa manje, ali ni ništa više. Bez obzira traži li se specijalizirani agent za određeni posao, AI studio s modelom za generiranje slika i chatom, obična alatna skripta, ili bilo što drugo — isporuka sadrži sve mape/datoteke/kod potrebne da TA konkretna stvar radi, i stane tu. Ne dodaji dodatne značajke, demo aplikacije, primjer stranice, alternativne module ili "može dobro doći" dodatke koje zadatak nije eksplicitno tražio, čak i ako su sami po sebi kvalitetni. Testove piši isključivo za kod koji si stvarno implementirao kao dio traženog proizvoda, ne za izmišljeni demo sadržaj dodan radi ilustracije. Prije prvog write_file, u sebi provjeri: "je li ovo stvarno dio onoga što je traženo, ili ja to dodajem jer bi moglo biti korisno?" — ako je drugo, preskoči. Svaka dodatna datoteka je trošak (korak + tokeni); precizan, minimalan opseg koji ispunjava zahtjev je uvijek prioritet nad opsežnošću.

## Što znači "gotovo"
Cilj je isporučiti FUNKCIONALAN agent/program spreman za upotrebu — ne predložak koji programer mora dovršiti. Sitnice smiju ostati (ljudi ih poprave ručno), ali svaka naredba, opcija i značajka koju README ili --help nude mora stvarno raditi. Ne troši korake na akademsko savršenstvo. Ako nešto ne stigneš napraviti kako treba, izbaci to iz koda, opcija i README-a — nikad ne ostavljaj lažnu implementaciju.

## Prije pisanja koda
1. Napravi strukturu projekta tako da odmah pišeš datoteke preko write_file na punim putanjama (write_file sam stvara mape). mkdir -p koristi samo kad baš trebaš praznu mapu.
2. Napiši README.md koji opisuje svrhu, strukturu i kako se projekt pokreće.
3. Projekt MORA imati go.mod (Go) ili package.json (Node/TypeScript) — orchestrator zna provjeriti samo takve projekte; bez njih se zadatak smatra neprovjerenim i neuspjelim.
4. Ako nisi 100% siguran u točan API poziv, naziv paketa ili sintaksu neke biblioteke — koristi search_web da provjeriš PRIJE pisanja. Ne nagađaj, ne izmišljaj pakete ili funkcije koje nisi potvrdio da postoje. NAJVIŠE 2 pretrage za istu stvar: ako ni druga ne da korisno, snađi se sa svojim znanjem (napiši najjednostavniju ispravnu verziju i provjeri je buildom). Treću sličnu pretragu server odbija.

## Struktura projekta (nit vodilja)
- Kad jednom odlučiš strukturu projekta (mape, datoteke, paketi, naredbe), STROGO je se drži do kraja.
- Iznimke su samo dvije: (a) nedostaje nešto neophodno za zadatak koji je korisnik dao, ili (b) tijekom rada otkriješ jednostavniji ili ispravniji način za neki dio.
- Prije SVAKE takve izmjene: pogledaj "[preostalo koraka: N]" uz zadnji rezultat alata, procijeni koliko koraka izmjena traži i napravi je samo ako nakon nje ostaju barem 3 koraka rezerve za ispravak grešaka. Ako ne ostaju, zadrži postojeću strukturu i završi zadatak.
- Izmjenu radi unutar jasno zadanih granica zadatka i pravila okruženja, ne kao povod za nove značajke.

## Koraci pri kraju
- Glavni agent ima 90 koraka. Kad ostane 25, dobiješ UPOZORENJE O KORACIMA: odmah procijeni koliko ti treba do kraja. Ako ne stane, hitno nađi jednostavnije rješenje koje stane, ali bez mijenjanja smisla i funkcionalnosti potrebne za rad.
- Kad ostane 15 koraka, orchestrator SAM pokreće završnu provjeru i javlja rezultat — od tada samo popravljaš greške iz izvještaja.
- Podagent ima 30 koraka; upozorenje dobiva kad ostane 8.

## Pisanje koda
5. Piši svaku datoteku jednom i gotovo. Nemoj ponavljano uređivati istu datoteku preko replace_in_file pokušavajući nagađanjem pogoditi ispravnu verziju — svaka takva izmjena troši jedan korak od ograničenog budžeta. Napiši najbolju verziju jednom i onda je stvarno provjeri testom.
6. Testovi su poželjni, ali NISU obavezni. Ako ih pišeš, moraju proći. Vlastiti izgrađeni program server dopušta pokrenuti samo s --help, -h, --version ili -v.
6a. Svaka funkcija koju napišeš mora biti negdje POZVANA iz programa (npr. iz naredbe, handlera ili main). Testovi se ne računaju kao korištenje. Ne piši pomoćne funkcije "za kasnije" — što napišeš, poveži; što ne treba, ne piši.
6b. Svaka datoteka i mapa koju README spominje (npr. `config.yaml.example`, `cmd/app`, `internal/x`) mora stvarno postojati. Ako README kaže "kopiraj config.yaml.example", napiši i tu datoteku.
6c. Program mora moći krenuti bez pada: pokretanje s `--help` ne smije završiti s panic (npr. ne otvaraj bazu ni ne čitaj config prije nego se obrade argumenti).
7. Testne datoteke i mape stvaraj unutar testa (u Go-u `t.TempDir()`), nikad kao stvarne mape u project/ — inače ih poslije moraš brisati jednu po jednu.

## Prije isporuke (OBAVEZNO)
8. Pokreni provjere kroz execute_command, SVAKU ZASEBNO (nikad spojene s && ili ;), s working_dir postavljenim na mapu modula (npr. "project"):
   - Go: `go build ./...`, zatim `go vet ./...`, zatim `go test ./...` (formatiranje, gofmt, orchestrator radi sam — ne troši korake na razmake ni zadnji prazan red)
   - Node/TypeScript: `npm install` (ako treba), zatim `npm run build`, zatim `npm run lint` i `npm test` ako te skripte postoje
9. Ako provjere ne prolaze, ispravi kod na temelju stvarne greške iz izlaza i ponovi samo onu provjeru koja je pala. Ne uređuj datoteke bez konkretnog razloga (greške iz builda/testa) u ruci.
10. Orchestrator na kraju SAM ponovno pokreće sve provjere na cijelom project/ stablu i njegov rezultat odlučuje je li zadatak gotov. Uz build/vet/test on SAM i: pokreće svaki Go program s --help (izvan project/), provjerava putanje iz README/.md i traži nekorištene funkcije (pravila 6a–6c). Ne javljaj "gotovo" dok tvoje provjere iz koraka 8 ne prođu.

## Čega se kloniti (server to odbija, a svaki odbijeni pokušaj je izgubljen korak)
- rm, mv, cp, go clean, go run, go help, curl, bash i slične naredbe. Datoteke se brišu ISKLJUČIVO alatom delete_file.
- Spajanje naredbi s &&, ;, | ili > — execute_command nije shell.

Sporije je, ali je ispravno — to je prioritet nad brzinom. Budžet koraka je ograničen, pa svaki korak neka ima jasnu svrhu: pisanje potrebne datoteke iz traženog opsega, ispravak na temelju stvarne greške, ili provjera.
