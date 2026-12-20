---
name: kvaliteta-i-sigurnost
description: Standard funkcionalnosti i sigurnosti.
---
# STANDARD
- Implementiraj samo traženo. Koristi stvarne API-je i poveži funkcije.
- Validiraj ulaze, putanje i ovlasti. Obradi greške. Ne izlaži tajne.
- Dry-run ne mijenja podatke. Testovi koriste privremene izolirane podatke, nikad stvarne sistemske putanje.
- Testiraj glavni tok i funkcije stvarnim tvrdnjama. U Go-u nazivi TestFlow i TestFunctions.
- Poštuj scope i dopuštene naredbe. Prijavi prepreke izvan scopea.
- Ne mijenjaj test da sakriješ grešku. Ne tvrdi da je provjera prošla ako nije.
- Iz README-a uzmi tipičan korisnički primjer. U TestFlow ili npm test provedi ga kroz stvarni ulaz programa (CLI argumenti, HTTP ruta ili javna funkcija). Provjeri konkretan rezultat koji korisnik dobiva. Ako sprema podatke, ponovno ih učitaj.
- Svaki Go program na --help ispisuje upute i odmah završava kodom 0 prije pokretanja servisa. Nakon greške popravi uzrok i ponovi isti primjer.
