package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

const (
	testAISettingsPath = "/api/account/ai-settings"
	testImportPath     = "/api/recipes/import"
	testNativeRecipe   = `{"id":123,"name":"Lemon Cake","description":"Bright and tender","prep_time_minutes":15,"ingredients":["1 1/2 cups flour","2 eggs"],"instructions":["Mix","Bake"],"category":"Dessert"}`
)

func newImportTestAPI(t *testing.T) *API {
	t.Helper()
	store, err := OpenSQLiteRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return &API{
		store:          store,
		aiCipher:       aiKeyCipher(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))),
		pageClient:     importHTTPClient(time.Second, true),
		providerClient: importHTTPClient(time.Second, false),
	}
}

func importTestAccount(t *testing.T, api *API, name string) (int64, *http.Cookie) {
	t.Helper()
	account, err := api.store.CreateAccount(Account{Name: name, TypicalServings: 2}, "unused")
	if err != nil {
		t.Fatal(err)
	}
	token := "import-test-" + name
	if err := api.store.CreateAccountSession(account.ID, hashSessionToken(token), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return account.ID, &http.Cookie{Name: accountSessionCookie, Value: token}
}

func importTestRequest(t *testing.T, api *API, cookie *http.Cookie, method, path, body string, status int) string {
	t.Helper()
	req := httptest.NewRequest(method, "https://meal-planner.example"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	newAPIHandler(api).ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	return w.Body.String()
}

func TestImportNativeRecipePreviewAndCRUD(t *testing.T) {
	api := newImportTestAPI(t)
	id, cookie := importTestAccount(t, api, "Baker")
	body := importTestRequest(t, api, cookie, "POST", testImportPath, `{"source":"json","json":`+testNativeRecipe+`}`, 200)
	var draft Recipe
	if err := json.Unmarshal([]byte(body), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.ID != 0 || draft.Name != "Lemon Cake" || draft.Description != "Bright and tender" ||
		draft.PrepTimeMinutes == nil || *draft.PrepTimeMinutes != 15 || len(draft.StructuredIngredients) != 2 ||
		draft.StructuredIngredients[0].Quantity != 1.5 || draft.StructuredIngredients[0].Unit != "cup" {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	recipes, err := api.store.ListRecipesForAccount(id)
	if err != nil || len(recipes) != 0 {
		t.Fatalf("preview wrote recipes: %v %v", recipes, err)
	}
	var ingredientCount int
	if err := api.store.db.QueryRow("SELECT count(*) FROM ingredients").Scan(&ingredientCount); err != nil || ingredientCount != 0 {
		t.Fatalf("preview wrote ingredients: %d %v", ingredientCount, err)
	}
	importTestRequest(t, api, cookie, "POST", "/api/recipes", body, 201)
	importTestRequest(t, api, cookie, "PUT", "/api/recipes/1", strings.ReplaceAll(body, "Lemon Cake", "Orange Cake"), 200)
	if result := importTestRequest(t, api, cookie, "GET", "/api/recipes", "", 200); !strings.Contains(result, "Orange Cake") {
		t.Fatal("updated recipe missing")
	}
	importTestRequest(t, api, cookie, "DELETE", "/api/recipes/1", "", 204)
	if result := importTestRequest(t, api, cookie, "GET", "/api/recipes", "", 200); strings.TrimSpace(result) != "[]" {
		t.Fatalf("recipe deletion returned %s", result)
	}

	for _, invalid := range []string{
		`{"source":"json","json":{`,
		`{"source":"json","json":{"name":"incomplete","ingredients":["salt"]}}`,
		`{"source":"json","json":null}`,
	} {
		importTestRequest(t, api, nil, "POST", testImportPath, invalid, 400)
	}
}

func TestRecipeDraftStructuredIngredientObjects(t *testing.T) {
	draft, err := parseRecipeDraft([]byte(`{"name":"Cake","ingredients":[{"name":"flour","quantity":"1 1/2","unit":"scoops"}],"instructions":"Mix\nBake"}`))
	if err != nil || len(draft.StructuredIngredients) != 1 || len(draft.Instructions) != 2 {
		t.Fatalf("unexpected draft: %+v, %v", draft, err)
	}
	if want := (RecipeIngredientInput{Name: "flour", Quantity: 1.5, Unit: "scoops"}); draft.StructuredIngredients[0] != want {
		t.Fatalf("structured ingredient changed: %+v", draft.StructuredIngredients[0])
	}
}

const testSchemaRecipe = `{"@context":"https://schema.org","@graph":[{"@type":"WebPage"},{"@type":["Recipe","Thing"],"name":"Soup &amp; Bread","description":"Quick lunch","prepTime":"PT1H15M","recipeIngredient":[{"name":"water","value":2,"unitText":"cups"},"salt to taste"],"recipeInstructions":[{"@type":"HowToSection","itemListElement":[{"@type":"HowToStep","text":"Boil the water."},{"text":"Season."}]}]}]}`

func TestImportSchemaRecipe(t *testing.T) {
	api := newImportTestAPI(t)
	testPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<script TYPE = 'application/ld+json'>` + testSchemaRecipe + `</script>`))
	}))
	defer testPage.Close()
	routeImportTestHost(api.pageClient, testPage)
	for _, input := range []string{
		`{"source":"json","json":` + testSchemaRecipe + `}`,
		`{"source":"url","url":"http://example.com/recipe"}`,
	} {
		body := importTestRequest(t, api, nil, "POST", testImportPath, input, 200)
		var draft Recipe
		if err := json.Unmarshal([]byte(body), &draft); err != nil {
			t.Fatal(err)
		}
		if draft.Name != "Soup & Bread" || draft.PrepTimeMinutes == nil || *draft.PrepTimeMinutes != 75 ||
			len(draft.Ingredients) != 2 || draft.Ingredients[0] != "2 cups water" ||
			len(draft.Instructions) != 2 || draft.Instructions[1] != "Season." || draft.StructuredIngredients != nil {
			t.Fatalf("unexpected schema draft: %+v", draft)
		}
	}
}

func routeImportTestHost(client *http.Client, server *httptest.Server) {
	transport := client.Transport.(*http.Transport)
	if server.TLS != nil {
		transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
}

func TestRecipeImportWithMockProvider(t *testing.T) {
	api := newImportTestAPI(t)
	_, cookie := importTestAccount(t, api, "Cook")
	_, other := importTestAccount(t, api, "Other")
	const raw = `{"source":"text","text":"Mix flour and bake a lemon cake."}`
	importTestRequest(t, api, nil, "POST", testImportPath, raw, 401)
	importTestRequest(t, api, cookie, "POST", testImportPath, raw, 422)
	importTestRequest(t, api, cookie, "PUT", testAISettingsPath, `{"base_url":"https://127.0.0.1/v1","model":"test"}`, 400)
	importTestRequest(t, api, cookie, "PUT", testAISettingsPath, `{"base_url":"https://example.com/v1/","model":"test","api_key":"test-provider-secret"}`, 200)

	seen := make(chan string, 8)
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-provider-secret" {
			t.Error("unexpected provider request path, method, or authorization")
		}
		var input struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Model != "test" || len(input.Messages) != 2 ||
			input.Messages[0].Role != "system" || input.Messages[1].Role != "user" {
			t.Error("unexpected provider payload")
			w.WriteHeader(400)
			return
		}
		content := input.Messages[1].Content
		switch content {
		case "timeout":
			<-r.Context().Done()
			return
		case "provider error":
			http.Error(w, "test-provider-secret", http.StatusTooManyRequests)
			return
		case "redirect":
			http.Redirect(w, r, "/unexpected", 307)
			return
		case "oversized":
			_, _ = w.Write(bytes.Repeat([]byte{'a'}, (512<<10)+1))
			return
		case "echo":
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "test-provider-secret"}}}})
			return
		}
		seen <- content
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": testNativeRecipe}}}})
	}))
	defer provider.Close()
	routeImportTestHost(api.providerClient, provider)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><nav>Not recipe navigation</nav><main><h1>Lemon cake</h1><p>Mix flour and bake.</p></main></html>"))
	}))
	defer page.Close()
	routeImportTestHost(api.pageClient, page)

	importTestRequest(t, api, cookie, "POST", testAISettingsPath+"/test", "", 204)
	<-seen
	importTestRequest(t, api, cookie, "POST", testImportPath, raw, 200)
	if content := <-seen; content != "Mix flour and bake a lemon cake." {
		t.Fatalf("incorrect raw text: %q", content)
	}
	const url = `{"source":"url","url":"http://example.com/cake"}`
	importTestRequest(t, api, other, "POST", testImportPath, url, 422)
	importTestRequest(t, api, cookie, "POST", testImportPath, url, 200)
	if content := <-seen; strings.Contains(content, "navigation") || !strings.Contains(content, "Mix flour and bake.") {
		t.Fatalf("incorrect webpage text: %q", content)
	}
	for _, input := range []string{"provider error", "redirect", "oversized", "echo"} {
		message := importTestRequest(t, api, cookie, "POST", testImportPath, `{"source":"text","text":"`+input+`"}`, 502)
		if strings.Contains(message, "test-provider-secret") {
			t.Fatal("provider error disclosed the key")
		}
	}
	api.providerClient.Timeout = 30 * time.Millisecond
	message := importTestRequest(t, api, cookie, "POST", testImportPath, `{"source":"text","text":"timeout"}`, 502)
	if !strings.Contains(message, "timed out") {
		t.Fatalf("missing timeout error: %s", message)
	}
}

func TestAISettingsKeyLifecycleAndIsolation(t *testing.T) {
	api := newImportTestAPI(t)
	id, cookie := importTestAccount(t, api, "First")
	_, other := importTestAccount(t, api, "Second")
	const settings = `"base_url":"https://example.com/v1","model":"mock"`
	importTestRequest(t, api, nil, "GET", testAISettingsPath, "", 401)
	check := func(method, input string, hasKey bool) {
		t.Helper()
		result := importTestRequest(t, api, cookie, method, testAISettingsPath, input, 200)
		var fields map[string]any
		if json.Unmarshal([]byte(result), &fields) != nil || len(fields) != 3 || fields["api_key_configured"] != hasKey ||
			strings.Contains(result, "secret") {
			t.Fatalf("incorrect or sensitive settings response: %s", result)
		}
	}
	readKey := func(want string) []byte {
		t.Helper()
		_, encrypted, err := api.store.getAISettings(id)
		if err != nil {
			t.Fatal(err)
		}
		size := api.aiCipher.NonceSize()
		if len(encrypted) < size || bytes.Contains(encrypted, []byte(want)) {
			t.Fatal("database did not contain ciphertext")
		}
		key, err := api.aiCipher.Open(nil, encrypted[:size], encrypted[size:], keyAccountData(id, "example.com"))
		if err != nil || string(key) != want {
			t.Fatalf("stored key cannot be recovered: %v", err)
		}
		return encrypted
	}
	check("PUT", "{"+settings+`,"api_key":"first-secret"}`, true)
	first := readKey("first-secret")
	check("PUT", "{"+settings+`,"api_key":""}`, true)
	if !bytes.Equal(first, readKey("first-secret")) {
		t.Fatal("empty input changed ciphertext")
	}
	check("PUT", "{"+settings+`,"api_key":"second-secret"}`, true)
	if bytes.Equal(first, readKey("second-secret")) {
		t.Fatal("replacement did not change ciphertext")
	}
	check("GET", "", true)
	result := importTestRequest(t, api, other, "GET", testAISettingsPath, "", 200)
	if !strings.Contains(result, `"api_key_configured":false`) || strings.Contains(result, "example.com") {
		t.Fatalf("provider settings crossed accounts: %s", result)
	}
	importTestRequest(t, api, other, "DELETE", testAISettingsPath, "", 204)
	check("GET", "", true)
	check("PUT", `{"base_url":"https://example.com/new/v1","model":"mock"}`, false)
	check("PUT", "{"+settings+"}", false)
	check("PUT", "{"+settings+`,"api_key":"second-secret"}`, true)
	check("PUT", `{"base_url":"https://other.example/v1","model":"mock","api_key":"new-secret"}`, true)
	check("PUT", "{"+settings+"}", false)
	check("PUT", "{"+settings+`,"api_key":"second-secret"}`, true)

	plaintext := httptest.NewRequest("PUT", testAISettingsPath, strings.NewReader("{"+settings+`,"api_key":"plaintext-secret"}`))
	plaintext.AddCookie(cookie)
	w := httptest.NewRecorder()
	newAPIHandler(api).ServeHTTP(w, plaintext)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "requires HTTPS") {
		t.Fatal("accepted API key on a non-local plaintext request")
	}

	api.aiCipher = nil
	importTestRequest(t, api, cookie, "PUT", testAISettingsPath, "{"+settings+`,"api_key":"missing-secret"}`, 503)
	importTestRequest(t, api, cookie, "POST", testAISettingsPath+"/test", "", 502)
	check("PUT", "{"+settings+`,"delete_api_key":true}`, false)
	_, encrypted, err := api.store.getAISettings(id)
	if err != nil || len(encrypted) != 0 {
		t.Fatalf("deleted key remained in active settings: %v", err)
	}
	importTestRequest(t, api, cookie, "DELETE", testAISettingsPath, "", 204)
	check("GET", "", false)
}

func TestRecipeImportSSRFProtection(t *testing.T) {
	api := newImportTestAPI(t)
	for _, blocked := range []string{
		"http://127.0.0.1", "http://169.254.169.254", "http://10.2.3.4", "http://[::1]",
		"http://[::ffff:127.0.0.1]", "http://localhost.", "http://example.com:8080", "http://user@example.com",
	} {
		importTestRequest(t, api, nil, "POST", testImportPath, `{"source":"url","url":"`+blocked+`"}`, 400)
	}
	for _, blocked := range []string{"100.100.100.200", "198.18.0.1", "0.0.0.10", "fc00::1", "fe80::1", "64:ff9b::a00:1"} {
		if publicImportIP(netip.MustParseAddr(blocked)) {
			t.Fatalf("accepted non-public address %s", blocked)
		}
	}
	if !publicImportIP(netip.MustParseAddr("93.184.216.34")) || !publicImportIP(netip.MustParseAddr("2606:4700::1111")) {
		t.Fatal("valid public IP was blocked")
	}
	if conn, err := dialPublicImportHost(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		conn.Close()
		t.Fatal("dialer accepted loopback")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/redirect" {
			t.Error("redirect was followed")
		}
		http.Redirect(w, r, "http://169.254.169.254/internal", 302)
	}))
	defer server.Close()
	routeImportTestHost(api.pageClient, server)
	importTestRequest(t, api, nil, "POST", testImportPath, `{"source":"url","url":"http://example.com/redirect"}`, 502)
}

func TestAIKeySubmissionBehindProxy(t *testing.T) {
	api := newImportTestAPI(t)
	req := httptest.NewRequest("PUT", "http://meal-planner.example/api/account/ai-settings", nil)
	req.Header.Set("Origin", "https://meal-planner.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	if api.secureAIKeyRequest(req) {
		t.Fatal("accepted a forwarded protocol without proxy trust")
	}
	api.trustLoopbackProxy = true
	if api.secureAIKeyRequest(req) {
		t.Fatal("accepted a forwarded protocol from a non-loopback peer")
	}
	req.RemoteAddr = "127.0.0.1:12345"
	if !api.secureAIKeyRequest(req) {
		t.Fatal("rejected HTTPS from the trusted loopback proxy")
	}
	req.Header.Set("X-Forwarded-Proto", "http")
	if api.secureAIKeyRequest(req) {
		t.Fatal("accepted plaintext through the trusted proxy")
	}
	req.Host = "localhost:8080"
	req.Header.Del("Origin")
	if api.secureAIKeyRequest(req) {
		t.Fatal("allowed a plaintext forwarded request to use the development exception")
	}
	req.Header.Del("X-Forwarded-Proto")
	req.Header.Set("Origin", "http://localhost:5173")
	if !api.secureAIKeyRequest(req) {
		t.Fatal("rejected Vite on loopback")
	}
}

func TestOptInLoopbackAIProvider(t *testing.T) {
	api := newImportTestAPI(t)
	_, cookie := importTestAccount(t, api, "Local")
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-mock-key" {
			t.Error("unexpected local provider request")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer provider.Close()

	baseURL := provider.URL + "/v1"
	settings := `{"base_url":"` + baseURL + `","model":"mock","api_key":"local-mock-key"}`
	importTestRequest(t, api, cookie, "PUT", testAISettingsPath, settings, 400)
	local := localAIProviderURL(baseURL)
	if local == nil {
		t.Fatal("loopback configuration was rejected")
	}
	api.localProviderURL = local.String()
	api.localProviderClient = localAIProviderClient(local)
	importTestRequest(t, api, cookie, "PUT", testAISettingsPath, settings, 200)
	importTestRequest(t, api, cookie, "POST", testAISettingsPath+"/test", "", 204)
	importTestRequest(t, api, cookie, "PUT", testAISettingsPath, strings.Replace(settings, "/v1", "/different", 1), 400)
	importTestRequest(t, api, cookie, "POST", testImportPath, `{"source":"url","url":"`+baseURL+`"}`, 400)
}
