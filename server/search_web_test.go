package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeTavily pokreće lokalni server koji glumi Tavily i bilježi zadnji zahtjev.
func fakeTavily(t *testing.T, status int, reply string) (*http.Request, *tavilyRequest, func()) {
	t.Helper()
	var gotReq http.Request
	var gotBody tavilyRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = *r
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("tijelo zahtjeva nije JSON: %v", err)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	old := tavilyEndpoint
	tavilyEndpoint = srv.URL
	resetSearchLimiter()
	return &gotReq, &gotBody, func() { tavilyEndpoint = old; srv.Close() }
}

const okReply = `{"answer":"Koristi http.NewRequest.","results":[
 {"title":"net/http docs","url":"https://pkg.go.dev/net/http","content":"Package http provides HTTP client and server implementations."},
 {"title":"Drugi","url":"https://example.com/2","content":""}]}`

func TestSearchWebWithKey(t *testing.T) {
	t.Setenv("TAVILY_API_KEY", "tajni-test-kljuc")
	req, body, done := fakeTavily(t, 200, okReply)
	defer done()

	out := searchWebTool(`{"query":"go http client"}`)

	if req.Method != "POST" {
		t.Errorf("metoda = %s, želim POST", req.Method)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer tajni-test-kljuc" {
		t.Errorf("Authorization = %q", got)
	}
	if req.Header.Get("X-Tavily-Access-Mode") != "" {
		t.Error("s ključem ne smije slati keyless header")
	}
	if body.Query != "go http client" || body.MaxResults != searchMaxResults {
		t.Errorf("krivo tijelo: %+v", body)
	}
	for _, want := range []string{"Sažetak: Koristi http.NewRequest.", "1. net/http docs", "https://pkg.go.dev/net/http", "2. Drugi"} {
		if !strings.Contains(out, want) {
			t.Errorf("izlaz ne sadrži %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "tajni-test-kljuc") {
		t.Error("ključ ne smije završiti u izlazu alata")
	}
}

func TestSearchWebKeyless(t *testing.T) {
	t.Setenv("TAVILY_API_KEY", "")
	req, _, done := fakeTavily(t, 200, `{"results":[]}`)
	defer done()

	out := searchWebTool(`{"query":"nesto"}`)

	if req.Header.Get("X-Tavily-Access-Mode") != "keyless" {
		t.Error("bez ključa mora slati X-Tavily-Access-Mode: keyless")
	}
	if req.Header.Get("Authorization") != "" {
		t.Error("bez ključa ne smije slati Authorization")
	}
	if !strings.Contains(out, "nema rezultata") {
		t.Errorf("očekujem poruku o praznim rezultatima, dobio: %s", out)
	}
}

func TestSearchWebHTTPError(t *testing.T) {
	t.Setenv("TAVILY_API_KEY", "x")
	_, _, done := fakeTavily(t, 429, `{"detail":"rate limit"}`)
	defer done()

	out := searchWebTool(`{"query":"nesto"}`)
	if !strings.Contains(out, "Tavily HTTP 429") || !strings.Contains(out, "rate limit") {
		t.Errorf("loša poruka greške: %s", out)
	}
}

func TestSearchWebEmptyQuery(t *testing.T) {
	if out := searchWebTool(`{"query":"   "}`); !strings.Contains(out, "prazan") {
		t.Errorf("prazan upit: %s", out)
	}
}

func TestSearchLimitPerTopic(t *testing.T) {
	_, _, done := fakeTavily(t, 200, okReply)
	defer done()

	if out := searchWebTool(`{"query":"pgx pool connect postgres"}`); strings.Contains(out, "ODBIJENA") {
		t.Fatalf("1. pretraga: %s", out)
	}
	if out := searchWebTool(`{"query":"how to connect pgx pool to postgres golang"}`); strings.Contains(out, "ODBIJENA") {
		t.Fatalf("2. pretraga: %s", out)
	}
	if out := searchWebTool(`{"query":"pgx connect postgres example"}`); !strings.Contains(out, "ODBIJENA") {
		t.Fatalf("3. slična pretraga mora biti odbijena: %s", out)
	}
	// druga tema i dalje radi
	if out := searchWebTool(`{"query":"cobra command flags bool"}`); strings.Contains(out, "ODBIJENA") {
		t.Fatalf("druga tema ne smije biti odbijena: %s", out)
	}
}

func TestSearchLimitTotal(t *testing.T) {
	_, _, done := fakeTavily(t, 200, okReply)
	defer done()
	topics := []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel", "india", "juliet", "kilo", "lima", "mike"}
	for i, tp := range topics {
		out := searchWebTool(`{"query":"` + tp + `"}`)
		refused := strings.Contains(out, "ODBIJENA")
		if i < searchMaxTotal && refused {
			t.Fatalf("pretraga %d odbijena prerano: %s", i+1, out)
		}
		if i >= searchMaxTotal && !refused {
			t.Fatalf("pretraga %d trebala je biti odbijena", i+1)
		}
	}
}
