package security

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"aicoder/internal/secrets"
	"aicoder/internal/stack"
)

// rule je determinističko pravilo koje se primjenjuje na pojedinačne retke datoteke.
type rule struct {
	ID           string
	Title        string
	Severity     Severity
	Kind         Kind
	Confidence   int
	Stacks       []string       // prazno = svi stackovi
	Exts         []string       // prazno = svi nastavci (.go, .ts, ...)
	PathContains []string       // prazno = bilo koja putanja
	Pattern      *regexp.Regexp // mora se pojaviti u retku
	RequireFile  *regexp.Regexp // pravilo vrijedi samo ako datoteka sadrži ovo
	AbsentFile   *regexp.Regexp // pravilo ne vrijedi ako datoteka sadrži ovo
	Rationale    string
	Fix          string
}

var (
	extGo    = []string{".go"}
	extJS    = []string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts"}
	extJSX   = []string{".jsx", ".tsx", ".js", ".ts", ".mjs", ".cjs"}
	stGo     = []string{stack.NameGo}
	stJS     = []string{stack.NameNodeJS, stack.NameNextJS}
	stNext   = []string{stack.NameNextJS}
	authFile = regexp.MustCompile(`(?i)(authoriz|authentic|\bauth\b|session|middleware|requireLogin|RequireAuth|verifyToken|checkAuth|getServerSession|withAuth|passport|jwt\.verify)`)
)

// rules sadrži sva deterministička pravila za Go, Next.js i Node.js.
var rules = []rule{
	// --- zajedničko: izlaganje tajni u logovima ------------------------------------------
	{
		ID:         "SECRET-LOGGED",
		Title:      "Tajna ili lozinka se logira",
		Severity:   SeverityHigh,
		Kind:       KindConfirmed,
		Confidence: 90,
		Pattern:    regexp.MustCompile(`(?i)(console\.(log|info|debug|warn|error)|fmt\.Print(f|ln)?|log\.(Print|Printf|Println)|println)\s*\([^\n]*(password|passwd|secret|token|api[_-]?key|apikey|authorization|credential)`),
		Rationale:  "Vrijednost tajne završava u logovima, gdje je dostupna svima koji čitaju logove.",
		Fix:        "Ne logiraj tajne; logiraj samo identifikator ili maskiranu vrijednost (npr. prvih 4 znaka).",
	},
	{
		ID:         "TLS-VERIFY-DISABLED",
		Title:      "Provjera TLS certifikata je onemogućena",
		Severity:   SeverityHigh,
		Kind:       KindConfirmed,
		Confidence: 95,
		Pattern:    regexp.MustCompile(`(?i)(InsecureSkipVerify\s*:\s*true|rejectUnauthorized\s*:\s*false|NODE_TLS_REJECT_UNAUTHORIZED\s*[:=]\s*["']?0)`),
		Rationale:  "Onemogućena provjera certifikata omogućuje napad čovjeka u sredini i lažiranje poslužitelja.",
		Fix:        "Ukloni onemogućavanje provjere; za lokalni razvoj dodaj vlastiti CA u certifikate.",
	},

	// --- Go: injection ---------------------------------------------------------------
	{
		ID:         "GO-SQL-INJECTION-FMT",
		Title:      "SQL upit sastavljen s fmt.Sprintf",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 95,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)(SELECT|INSERT\s+INTO|UPDATE|DELETE\s+FROM)\b[^\n]*(%s|%v|%d)`),
		Rationale:  "Vrijednosti umetnute u SQL kroz fmt.Sprintf (%s/%v/%d) omogućuju SQL injection.",
		Fix:        "Koristi parametrizirani upit: db.Query(\"SELECT ... WHERE id = $1\", id).",
	},
	{
		ID:         "GO-SQL-INJECTION-CONCAT",
		Title:      "SQL upit sastavljen spajanjem stringova",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 90,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)(SELECT|INSERT|UPDATE|DELETE)\b[^"\n]*"\s*\+`),
		Rationale:  "String konkatenacija u SQL upitu prenosi korisnički unos izravno u upit.",
		Fix:        "Koristi parametrizirane argumente upita (placeholdere $1, ?) umjesto spajanja.",
	},
	{
		ID:         "GO-COMMAND-INJECTION-SHELL",
		Title:      "Naredba se izvršava kroz ljusku (sh -c)",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 90,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)exec\.Command(Context)?\s*\(\s*"(sh|bash|/bin/sh|/bin/bash|cmd|cmd\.exe|powershell)"`),
		Rationale:  "Pozivanje ljuske s -c omogućuje command injection ako argument sadrži korisnički unos.",
		Fix:        "Izvrši program izravno s eksplicitnim argumentima: exec.Command(\"git\", \"status\") i bez ljuske.",
	},
	{
		ID:         "GO-COMMAND-INJECTION-CONCAT",
		Title:      "Argumenti naredbe se sastavljaju spajanjem/Sprintfom",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 85,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)exec\.Command(Context)?\s*\([^)\n]*(fmt\.Sprintf|\+)`),
		Rationale:  "Sastavljanje argumenta naredbe iz varijabli prenosi korisnički unos u izvršavanje programa.",
		Fix:        "Proslijedi argumente kao odvojene elemente slicea i validiraj ih protiv dopuštenih vrijednosti.",
	},
	{
		ID:         "GO-COMMAND-FROM-INPUT",
		Title:      "Naredba se gradi iz HTTP/korisničkog unosa",
		Severity:   SeverityHigh,
		Kind:       KindHeuristic,
		Confidence: 65,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)exec\.Command(Context)?\s*\([^)\n]*(r\.(URL|Form|Body)|req\.|URL\.Query|FormValue|c\.Param|mux\.Vars|chi\.URLParam|os\.Args)`),
		Rationale:  "Argument naredbe dolazi iz korisničkog unosa; bez whitelista to je command injection.",
		Fix:        "Ne gradij naredbe iz korisničkog unosa; koristi fiksni popis dopuštenih operacija.",
	},

	// --- Go: nesigurne putanje -------------------------------------------------------
	{
		ID:         "GO-PATH-TRAVERSAL",
		Title:      "Putanja datoteke se gradi iz korisničkog unosa",
		Severity:   SeverityHigh,
		Kind:       KindHeuristic,
		Confidence: 65,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)(filepath\.Join|os\.(Open|OpenFile|ReadFile|Create|Remove|RemoveAll)|ioutil\.ReadFile)\s*\([^\n]*(r\.(URL|Form|Body)|URL\.Query|Query\(\)\.Get|FormValue|mux\.Vars|chi\.URLParam|req\.)`),
		Rationale:  "Korisnički unos u putanji datoteke omogućuje path traversal (npr. ../../etc/passwd).",
		Fix:        "Očisti putanju (filepath.Clean), provjeri da je unutar dopuštenog korijena (filepath.Rel) ili koristi whitelist imena.",
	},

	// --- Go: kriptografija i dozvole ---------------------------------------------------
	{
		ID:         "GO-WEAK-HASH",
		Title:      "Slaba hash funkcija (md5/sha1)",
		Severity:   SeverityMedium,
		Kind:       KindConfirmed,
		Confidence: 80,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)(md5\.(New|Sum)|sha1\.(New|Sum))`),
		Rationale:  "MD5 i SHA-1 nisu sigurni za lozinke ni potpise jer se lako razbijaju.",
		Fix:        "Za lozinke koristi bcrypt ili argon2id (golang.org/x/crypto/bcrypt), za potpise SHA-256.",
	},
	{
		ID:         "GO-WEAK-RANDOM",
		Title:      "math/rand za sigurnosne vrijednosti",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 60,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)(math/rand|rand\.(Intn|Int63|Int31|Float64|Read|NewSource|New))`),
		AbsentFile: regexp.MustCompile(`crypto/rand`),
		Rationale:  "math/rand je predvidljiv i ne smije se koristiti za tokene, sesije ni ključeve.",
		Fix:        "Koristi crypto/rand (npr. rand.Read) za generiranje tokena i ključeva.",
	},
	{
		ID:         "GO-PERMISSIVE-PERMS",
		Title:      "Pretjerano permisivne dozvole datoteke/direktorija",
		Severity:   SeverityLow,
		Kind:       KindHeuristic,
		Confidence: 70,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)os\.(MkdirAll|WriteFile|OpenFile|Chmod)\s*\([^\n]*(0?777|0?666|0?776|0?766)`),
		Rationale:  "Dozvole 0777/0666 dopuštaju drugim korisnicima izmjenu datoteka.",
		Fix:        "Koristi 0755 za direktorije i 0644 (ili 0600 za tajne) za datoteke.",
	},
	{
		ID:         "GO-PERMISSIVE-FILE-SERVER",
		Title:      "http.FileServer poslužuje korijenski direktorij",
		Severity:   SeverityHigh,
		Kind:       KindConfirmed,
		Confidence: 88,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)http\.FileServer\s*\(\s*http\.Dir\s*\(\s*"(/|\.|\./|\.\.)"\s*\)`),
		Rationale:  "Posluživanje korijenskog radnog direktorija izlaže izvorni kod i skrivene datoteke (npr. .env).",
		Fix:        "Poslužuj izdvojeni direktorij s javnim datotekama (npr. ./public) i onemogući directory listing.",
	},
	{
		ID:         "GO-MISSING-AUTH",
		Title:      "Osjetljiva ruta bez provjere autentikacije/autorizacije",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 55,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)\.(HandleFunc|Handle|Get|Post|Put|Delete|Patch|Route|Mount)\s*\(\s*"(/)?(api/)?(admin|internal|private|account|billing|dashboard|user)`),
		AbsentFile: authFile,
		Rationale:  "Ruta s osjetljivim resursom registrirana je u datoteci u kojoj nema provjere identiteta ni ovlasti.",
		Fix:        "Dodaj middleware za autentikaciju i provjeru uloge prije handlera (npr. r.Group(func(r chi.Router){ r.Use(authMiddleware); ... })).",
	},
	{
		ID:         "GO-UNSAFE-HTML",
		Title:      "template.HTML/JS/URL s dinamičkom vrijednošću",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 60,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)template\.(HTML|JS|URL|JSStr)\s*\(\s*[a-zA-Z_][a-zA-Z0-9_.]*\s*\)`),
		Rationale:  "Pretvorba u template.HTML isključuje automatsko escapiranje i može dovesti do XSS-a.",
		Fix:        "Ne koristi template.HTML nad korisničkim sadržajem; ako je nužno, sanitiziraj ga (npr. bluemonday).",
	},
	{
		ID:         "GO-CORS-WILDCARD",
		Title:      "CORS dopušta svako porijeklo",
		Severity:   SeverityLow,
		Kind:       KindHeuristic,
		Confidence: 65,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`(?i)Access-Control-Allow-Origin"\s*,\s*"\*"`),
		Rationale:  "Dopuštanje svakog porijekla izlaže API bilo kojoj web stranici.",
		Fix:        "Ograniči Access-Control-Allow-Origin na popis dopuštenih domena iz konfiguracije.",
	},

	// --- JavaScript/TypeScript (Next.js i Node.js): XSS i izvršavanje koda ------------
	{
		ID:         "NEXT-DANGEROUS-HTML",
		Title:      "dangerouslySetInnerHTML ubacuje HTML u DOM",
		Severity:   SeverityHigh,
		Kind:       KindConfirmed,
		Confidence: 85,
		Stacks:     stJS,
		Exts:       extJSX,
		Pattern:    regexp.MustCompile(`dangerouslySetInnerHTML\s*=\s*\{\s*\{\s*__html`),
		Rationale:  "Neescapirani HTML u Reactu je izravan XSS vektor.",
		Fix:        "Koristi tekstualni sadržaj ili sanitiziraj HTML (DOMPurify) prije ubačaja.",
	},
	{
		ID:         "JS-EVAL",
		Title:      "eval / new Function nad dinamičkim kodom",
		Severity:   SeverityHigh,
		Kind:       KindConfirmed,
		Confidence: 88,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(\beval\s*\(|new\s+Function\s*\()`),
		Rationale:  "Izvršavanje stringa kao koda omogućuje izvršavanje proizvoljnog koda (RCE) ako string sadrži korisnički unos.",
		Fix:        "Ukloni eval; koristi JSON.parse za podatke i eksplicitnu logiku za izračune.",
	},
	{
		ID:         "JS-COMMAND-INJECTION-TEMPLATE",
		Title:      "child_process naredba s ${} interpolacijom",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 90,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile("(?i)(exec|execSync|execFile|execFileSync)\\s*\\(\\s*`[^`]*\\$\\{"),
		Rationale:  "Interpolacija varijable u naredbu ljuske omogućuje command injection.",
		Fix:        "Koristi execFile/spawn s nizom argumenata i bez ljuske (shell: false).",
	},
	{
		ID:         "JS-COMMAND-INJECTION-CONCAT",
		Title:      "child_process naredba sastavljena spajanjem stringova",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 85,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(exec|execSync)\s*\([^)\n]*\+\s*[a-zA-Z_$]`),
		Rationale:  "Spajanje varijable u naredbu ljuske omogućuje command injection.",
		Fix:        "Proslijedi argumente kao polje: execFile(\"git\", [\"log\", ref]).",
	},
	{
		ID:         "JS-SHELL-TRUE",
		Title:      "spawn/execFile s shell: true",
		Severity:   SeverityHigh,
		Kind:       KindHeuristic,
		Confidence: 70,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)shell\s*:\s*true`),
		Rationale:  "shell: true prosljeđuje argumente ljusci, što otvara put command injectionu.",
		Fix:        "Ukloni shell: true i proslijedi argumente kao polje.",
	},
	{
		ID:         "JS-SQL-INJECTION-TEMPLATE",
		Title:      "SQL upit s ${} interpolacijom",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 90,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile("(?i)(SELECT|INSERT|UPDATE|DELETE)[^`'\"]*\\$\\{"),
		Rationale:  "Interpolacija vrijednosti u SQL string omogućuje SQL injection.",
		Fix:        "Koristi parametrizirane upite: db.query(\"SELECT * FROM users WHERE id = $1\", [id]).",
	},
	{
		ID:         "JS-SQL-INJECTION-CONCAT",
		Title:      "SQL upit sastavljen spajanjem stringova",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 85,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(SELECT|INSERT|UPDATE|DELETE)\b[^"'\n]*"\s*\+`),
		Rationale:  "Spajanje korisničkog unosa u SQL upit omogućuje SQL injection.",
		Fix:        "Koristi parametrizirane upite s placeholderima.",
	},

	// --- Next.js: izlaganje tajni i autorizacija --------------------------------------
	{
		ID:         "NEXT-PUBLIC-SECRET",
		Title:      "Tajna s NEXT_PUBLIC_ prefiksom završava u klijentskom bundleu",
		Severity:   SeverityCritical,
		Kind:       KindConfirmed,
		Confidence: 92,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)NEXT_PUBLIC_[A-Z0-9_]*(SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE|API_?KEY|CREDENTIAL)`),
		Rationale:  "Sve što počinje s NEXT_PUBLIC_ ubacuje se u javni JavaScript bundle i vidljivo je svakom posjetitelju.",
		Fix:        "Premjesti vrijednost u server-side varijablu (bez NEXT_PUBLIC_ prefiksa) i koristi je u route handleru/server akciji.",
	},
	{
		ID:          "NEXT-SERVER-ENV-IN-CLIENT",
		Title:       "Server-side environment varijabla u 'use client' datoteci",
		Severity:    SeverityHigh,
		Kind:        KindHeuristic,
		Confidence:  60,
		Stacks:      stJS,
		Exts:        extJS,
		RequireFile: regexp.MustCompile(`(?m)^\s*['"]use client['"]`),
		Pattern:     regexp.MustCompile(`(?i)process\.env\.[A-Z0-9_]*(SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE|API_?KEY)`),
		Rationale:   "Klijentska komponenta ne smije čitati tajne iz process.env; vrijednost je izložena u browseru.",
		Fix:         "Dohvati podatke u server komponenti/route handleru i pošalji klijentu samo nužne, javne podatke.",
	},
	{
		ID:           "NEXT-API-NO-AUTH",
		Title:        "API ruta bez provjere autentikacije",
		Severity:     SeverityMedium,
		Kind:         KindHeuristic,
		Confidence:   55,
		Stacks:       stNext,
		Exts:         extJS,
		PathContains: []string{"app/api/", "pages/api/", "/api/", "route.ts", "route.js"},
		Pattern:      regexp.MustCompile(`(?i)export\s+(default\s+)?(async\s+)?function\s+(GET|POST|PUT|PATCH|DELETE|handler)`),
		AbsentFile:   authFile,
		Rationale:    "Route handler obrađuje zahtjev, a u datoteci nema provjere sesije ni autorizacije.",
		Fix:          "Provjeri sesiju na početku handlera (npr. const session = await auth(); if (!session) return new Response('Unauthorized', { status: 401 })).",
	},

	// --- Node.js: autorizacija, putanje i konfiguracija -------------------------------
	{
		ID:         "NODE-PATH-TRAVERSAL",
		Title:      "Putanja datoteke se gradi iz korisničkog unosa",
		Severity:   SeverityHigh,
		Kind:       KindHeuristic,
		Confidence: 65,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(fs\.(readFile|readFileSync|createReadStream|writeFile|writeFileSync|unlink|unlinkSync)|fs\.promises\.\w+|res\.(sendFile|download))\s*\([^\n]*(req\.(query|params|body|url)|searchParams\.get|ctx\.(query|params)|request\.(query|nextUrl))`),
		Rationale:  "Korisnički unos u putanji datoteke omogućuje čitanje ili brisanje datoteka izvan dopuštenog direktorija.",
		Fix:        "Razriješi putanju s path.resolve i provjeri path.relative(allowedDir, resolved) da ne počinje s '..'.",
	},
	{
		ID:         "NODE-MISSING-AUTH",
		Title:      "Osjetljiva Express ruta bez provjere autentikacije",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 55,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile("(?i)(app|router)\\.(get|post|put|delete|patch|all|use)\\s*\\(\\s*['\"`](/(api/)?(admin|internal|private|account|billing|dashboard|user))"),
		AbsentFile: authFile,
		Rationale:  "Ruta s osjetljivim resursom nema middleware za autentikaciju/autorizaciju u istoj datoteci.",
		Fix:        "Dodaj middleware: router.get('/admin/users', requireAuth, requireRole('admin'), handler).",
	},
	{
		ID:         "NODE-PERMISSIVE-CORS",
		Title:      "CORS dopušta svako porijeklo",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 70,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(cors\s*\(\s*\{\s*origin\s*:\s*['"]\*['"]|app\.use\s*\(\s*cors\s*\(\s*\)\s*\)|origin\s*:\s*true)`),
		Rationale:  "CORS bez ograničenja dopušta bilo kojoj stranici čitanje API odgovora s kolačićima korisnika.",
		Fix:        "Postavi cors({ origin: ['https://moja-domena.hr'], credentials: true }).",
	},
	{
		ID:         "NODE-TOKEN-LOCALSTORAGE",
		Title:      "Sesijski token pohranjen u localStorage",
		Severity:   SeverityLow,
		Kind:       KindHeuristic,
		Confidence: 65,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(localStorage|sessionStorage)\.setItem\s*\(\s*['"` + "`" + `][^'"` + "`" + `]*(token|jwt|session|auth)`),
		Rationale:  "Token u localStorage dostupan je svakoj XSS ranjivosti na stranici.",
		Fix:        "Pohrani token u httpOnly, Secure, SameSite kolačić koji postavlja server.",
	},
	{
		ID:         "NODE-REGEXP-INJECTION",
		Title:      "new RegExp s dinamičkim uzorkom",
		Severity:   SeverityLow,
		Kind:       KindHeuristic,
		Confidence: 55,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`new\s+RegExp\s*\(\s*[a-zA-Z_$][a-zA-Z0-9_$.]*`),
		Rationale:  "Korisnički uzorak u RegExp može dovesti do ReDoS napada ili neočekivanog匹配.",
		Fix:        "Escape korisnički unos ili ograniči duljinu uzorka; razmotri indeksiranje umjesto regularnog izraza.",
	},
	{
		ID:         "NODE-MASS-ASSIGNMENT",
		Title:      "Model se puni izravno iz req.body",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 60,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(\.(findOne|findOneAndUpdate|updateOne|updateMany|create|save)\s*\(\s*req\.body|new\s+[A-Z][A-Za-z0-9_]*\s*\(\s*req\.body\s*\))`),
		Rationale:  "Prosljeđivanje cijelog req.body dopušta korisniku postavljanje polja koja ne smije mijenjati (npr. isAdmin, role).",
		Fix:        "Eksplicitno odaberi dopuštena polja (const { name, email } = req.body) ili koristi validacijsku shemu (zod/joi).",
	},

	// --- validacija ulaza ---------------------------------------------------------------
	{
		ID:         "GO-BODY-NO-LIMIT",
		Title:      "Tijelo zahtjeva se dekodira bez ograničenja veličine",
		Severity:   SeverityMedium,
		Kind:       KindHeuristic,
		Confidence: 55,
		Stacks:     stGo,
		Exts:       extGo,
		Pattern:    regexp.MustCompile(`json\.NewDecoder\s*\(\s*r\.Body\s*\)`),
		AbsentFile: regexp.MustCompile(`(MaxBytesReader|LimitReader|ContentLength)`),
		Rationale:  "Bez ograničenja veličine tijela napadač može poslati ogroman JSON i iscrpiti memoriju (DoS), a polja se pritom ne validiraju.",
		Fix:        "Ograniči tijelo (r.Body = http.MaxBytesReader(w, r.Body, 1<<20)) i validiraj obavezna polja prije upotrebe.",
	},
	{
		ID:         "JS-UNVALIDATED-NUMBER",
		Title:      "Brojčani parametar zahtjeva bez provjere valjanosti",
		Severity:   SeverityLow,
		Kind:       KindHeuristic,
		Confidence: 50,
		Stacks:     stJS,
		Exts:       extJS,
		Pattern:    regexp.MustCompile(`(?i)(parseInt|Number)\s*\(\s*req\.(query|params|body)`),
		AbsentFile: regexp.MustCompile(`(?i)(isNaN|Number\.isFinite|zod|yup|joi|\.parse\()`),
		Rationale:  "parseInt/Number nad korisničkim unosom vraća NaN ili proizvoljan broj koji završava u upitima i izračunima.",
		Fix:        "Validiraj ulaz shemom (npr. zod: z.coerce.number().int().positive()) i odbij zahtjev s HTTP 400 prije upotrebe.",
	},
}

// ruleApplies provjerava vrijedi li pravilo za datoteku i stack.
func ruleApplies(r rule, relLower, ext string, stacks []string, content string) bool {
	if len(r.Exts) > 0 && !containsString(r.Exts, ext) {
		return false
	}
	if len(r.PathContains) > 0 {
		found := false
		for _, p := range r.PathContains {
			if strings.Contains(relLower, p) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(r.Stacks) > 0 {
		found := false
		for _, s := range stacks {
			if containsString(r.Stacks, s) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if r.RequireFile != nil && !r.RequireFile.MatchString(content) {
		return false
	}
	if r.AbsentFile != nil && r.AbsentFile.MatchString(content) {
		return false
	}
	return true
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// effectiveStacks spaja stackove projekta sa stackom prepoznatim iz putanje datoteke.
func effectiveStacks(rel string, stacks []string) []string {
	out := append([]string{}, stacks...)
	if fs := stack.DetectFile(rel); fs != stack.NameAny && !containsString(out, fs) {
		out = append(out, fs)
	}
	if len(out) == 0 {
		out = append(out, stack.NameAny)
	}
	return out
}

// truncate skraćuje string na max znakova (rune-safe).
func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// scanContent primjenjuje deterministička pravila i detekciju tajni na jednu datoteku.
func scanContent(rel, content string, stacks []string, opts Options) []Finding {
	relSlash := strings.TrimPrefix(filepath.ToSlash(rel), "./")
	relLower := strings.ToLower(relSlash)
	ext := strings.ToLower(filepath.Ext(relSlash))
	eff := effectiveStacks(relSlash, stacks)
	primary := eff[0]

	lines := strings.Split(content, "\n")
	findings := make([]Finding, 0, 4)
	seen := map[string]bool{}
	key := func(ruleID string, line int) string { return ruleID + "|" + fmt.Sprint(line) }

	for _, r := range rules {
		if !ruleApplies(r, relLower, ext, eff, content) {
			continue
		}
		for i, line := range lines {
			if !r.Pattern.MatchString(line) {
				continue
			}
			if seen[key(r.ID, i+1)] {
				continue
			}
			seen[key(r.ID, i+1)] = true
			findings = append(findings, Finding{
				RuleID:     r.ID,
				Title:      r.Title,
				File:       relSlash,
				Line:       i + 1,
				Severity:   r.Severity,
				Kind:       r.Kind,
				Confidence: r.Confidence,
				Source:     SourceRule,
				Evidence:   truncate(strings.TrimSpace(line), 200),
				Rationale:  r.Rationale,
				Fix:        r.Fix,
				Stack:      primary,
			})
		}
	}

	// Ugrađene tajne: uvijek critical + confirmed, ali se vrijednost u nalazu redaktira.
	for _, m := range secrets.Scan(content) {
		line := 1 + strings.Count(content[:m.Start], "\n")
		if seen[key("SECRET-HARDCODED", line)] {
			continue
		}
		seen[key("SECRET-HARDCODED", line)] = true
		evidence := ""
		if line-1 < len(lines) {
			evidence = truncate(secrets.Redact(strings.TrimSpace(lines[line-1])), 200)
		}
		findings = append(findings, Finding{
			RuleID:     "SECRET-HARDCODED",
			Title:      fmt.Sprintf("Ugrađena tajna u kodu (%s)", m.Kind),
			File:       relSlash,
			Line:       line,
			Severity:   SeverityCritical,
			Kind:       KindConfirmed,
			Confidence: 95,
			Source:     SourceRule,
			Evidence:   evidence,
			Rationale:  "Tajna je dio izvornog koda i tako završava u repozitoriju, povijesti Gita i svakoj kopiji projekta.",
			Fix:        fmt.Sprintf("Premjesti vrijednost u environment varijablu (%s), ukloni je iz koda i rotiraj kompromitiranu tajnu.", secretEnvName(m.Kind)),
			Stack:      primary,
		})
	}

	return Filter(findings, opts.MinSeverity)
}

// secretEnvName predlaže naziv environment varijable za vrstu tajne.
func secretEnvName(kind string) string {
	switch kind {
	case "openai_key":
		return "AICODER_API_KEY"
	case "aws_access_key":
		return "AWS_ACCESS_KEY_ID"
	case "github_token":
		return "GITHUB_TOKEN"
	case "jwt":
		return "JWT_SECRET"
	case "private_key":
		return "TLS_PRIVATE_KEY_FILE"
	default:
		return "APP_SECRET"
	}
}
