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
