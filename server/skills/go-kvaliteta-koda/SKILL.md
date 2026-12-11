---
name: go-kvaliteta-koda
description: Konvencije za pisanje i provjeru Go koda u ovom projektu. Koristi prije pisanja ili izmjene bilo koje .go datoteke.
---

# Go kvaliteta koda

## Obavezne provjere prije završetka zadatka
Svaku pokreni ZASEBNO kroz execute_command (program "go" ili "gofmt", argumenti odvojeno, working_dir = mapa s go.mod, npr. "project"):
- `gofmt -l .` ne smije ništa ispisati (sve je formatirano). Ako ispiše datoteke, pokreni `go fmt ./...` pa ponovno `gofmt -l .`.
- `go vet ./...` prolazi bez upozorenja
- `go build ./...` prolazi bez grešaka
- `go test ./...` prolazi

## Konvencije
- Error handling: vraćaj error, ne panici u library kodu. `panic` samo u `main()` za fatalne startup greške.
- Imena: kratka, idiomatska (`err`, `ctx`, `i` za brojače), ne `errorVariable`.
- Komentari na izvoznim (exported) funkcijama/tipovima počinju imenom funkcije: `// ReadFile čita...`
- Nove funkcije koje rade I/O ili pozivaju vanjske servise primaju `context.Context` kao prvi parametar kad god je to prirodno u postojećem kodu.
- Ako CLI flag treba primiti više vrijednosti (npr. `-path a -path b`), NE koristi `flag.String` (zadnja vrijednost tiho pobijedi). Napravi vlastiti tip koji implementira `flag.Value` i to pokrij testom — ili u README/--help nemoj tvrditi da se flag može ponoviti.

## Testovi
- Table-driven stil kad testiraš više ulaza/izlaza iste funkcije.
- Datoteke i mape potrebne za test stvaraj u `t.TempDir()` unutar testa — nikad kao stvarne mape u projektu.
- Ponašanje programa (npr. skeniranje mapa, ispis rezultata) testiraj pozivanjem funkcija iz testa, ne ručnim pokretanjem izgrađenog programa (server dopušta pokrenuti vlastiti program samo s --help/-h/--version/-v).
- Ne piši testove koji ovise o vanjskoj mreži/bazi bez mock-a/stuba.

## Kad nešto ne prolazi
Ne označavaj zadatak kao `done` dok sve četiri provjere iznad stvarno ne prođu.

## Poznate zamke (prije nego pozoveš naredbu, provjeri sintaksu)
- `gofmt -l .` je ispravno — `go fmt -l` NIJE (go fmt ne podržava -l flag).
- `go help`, `go run`, `go clean` i `go install` server NE dopušta. Ako nisi siguran za sintaksu ili flag, koristi search_web.
- Prije svakog `execute_command` poziva, mentalno provjeri: postoji li ovaj alat/flag stvarno, i je li na popisu dopuštenih naredbi?

## Samo-provjera prije "done" (hvataj propuste, ne čekaj da postanu greške)
Prije nego zadatak označiš gotovim, provjeri ove stvari koje NE izazivaju build/vet grešku ali su propusti:
- Je li svaka greška (`error`) stvarno obrađena, a ne tiho ignorirana (`_ = err` bez razloga)?
- Jesu li pokriveni očiti edge-case-ovi (prazan input, nil pointer, prekoračenje granica, negativne vrijednosti)?
- Jesu li svi resursi zatvoreni (`defer f.Close()`, `defer conn.Close()`)?
- Jesu li imena funkcija/varijabli konačna, bez privremenih imena (`foo`, `tmp`, `x`, `data2`)?
- Nema li zaboravljenih debug ispisa (`fmt.Println`, `log.Println` koji ne pripadaju finalnoj verziji)?
- Odgovara li README i `--help` tekst onome što kod STVARNO radi (flagovi, zadane vrijednosti)?

Ako bilo što od ovoga nije pokriveno, to je propust — ispravi ga PRIJE nego kažeš da je zadatak gotov. Ne čekaj da ti korisnik to kasnije ukaže.
