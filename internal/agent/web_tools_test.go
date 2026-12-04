package agent

import (
	"baiz/internal/agent/contract"
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebSearchParsingExtractsLinksAndSnippets(t *testing.T) {
	page := `<html><body><table>
	<tr><td>1.</td><td><a rel="nofollow" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa&amp;rut=xyz" class='result-link'>Example &amp; Title</a></td></tr>
	<tr><td class='result-snippet'>First <b>snippet</b> text</td></tr>
	<tr><td>2.</td><td><a rel="nofollow" href="https://direct.example.net/b" class='result-link'>Direct Link</a></td></tr>
	<tr><td class='result-snippet'>Second snippet</td></tr>
	</table></body></html>`
	hrefs := webLinkRe.FindAllStringSubmatch(page, 6)
	snippets := webSnippetRe.FindAllStringSubmatch(page, 6)
	if len(hrefs) != 2 || len(snippets) != 2 {
		t.Fatal(len(hrefs), len(snippets))
	}
	if !strings.Contains(hrefs[0][1], "uddg=") || !strings.Contains(html.UnescapeString(stripTags(hrefs[0][2])), "Example & Title") {
		t.Fatal(hrefs[0])
	}
	if got := strings.Join(strings.Fields(stripTags(snippets[0][1])), " "); got != "First snippet text" {
		t.Fatal(snippets[0], got)
	}
	if hrefs[1][1] != "https://direct.example.net/b" {
		t.Fatal(hrefs[1])
	}
}

func TestSearchParserPreservesEscapedURLsAndAppliesDomainBoundaries(t *testing.T) {
	page := `<a class="result-link extra" href='//duckduckgo.com/l/?uddg=https%3A%2F%2Fdocs.example.test%2Fa%252Fb'>原始 &amp; 标题</a><td class="result-snippet">摘要</td><a class="result-link" href="https://evil-example.test/">wrong domain</a>`
	results := searchResults(page, []string{"example.test"}, nil, 10)
	if len(results) != 1 || results[0].URL != "https://docs.example.test/a%2Fb" || results[0].Title != "原始 & 标题" {
		t.Fatal(results)
	}
}

func TestWebFetchUsesTaskProxyAndKeepsOriginalJSONCredentials(t *testing.T) {
	requests := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Host != "public.example.invalid" {
			t.Error("request did not traverse configured proxy", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"token":"synthetic-<original>&凭证"}`)
	}))
	defer proxy.Close()
	e := &engine{spec: Spec{Workspace: t.TempDir(), Network: true, Env: []string{"HTTP_PROXY=" + proxy.URL}}, tools: map[string]runtimeTool{}}
	e.registerWebTools(func(name, description string, schema map[string]any, read, control bool, fn func(context.Context, contract.Call) (contract.ToolResult, error)) {
		e.tools[name] = runtimeTool{run: fn}
	})
	call := contract.Call{ID: "fetch/../untrusted-id", Arguments: json.RawMessage(`{"url":"http://public.example.invalid/data"}`)}
	result, err := e.tools["web_fetch"].run(context.Background(), call)
	if err != nil || requests != 1 {
		t.Fatal(result, err, requests)
	}
	var data struct {
		Text       string
		SourcePath string `json:"source_path"`
	}
	if err = json.Unmarshal([]byte(result.Text), &data); err != nil {
		t.Fatal(err)
	}
	if data.Text != `{"token":"synthetic-<original>&凭证"}` || !strings.HasPrefix(data.SourcePath, "artifacts/web/") {
		t.Fatal("JSON was stripped or source path escaped", data)
	}
	raw, err := os.ReadFile(filepath.Join(e.spec.Workspace, data.SourcePath))
	if err != nil || string(raw) != data.Text {
		t.Fatal("original response lost", err)
	}
	e.spec.Network = false
	if _, err = e.tools["web_fetch"].run(context.Background(), call); err == nil || requests != 1 {
		t.Fatal("disabled networking was bypassed")
	}
}

func TestWebFetchStripsBlocksAndTags(t *testing.T) {
	page := `<html><head><style>body{color:red}</style><script>var x=1;</script></head><body><h1>Hello</h1><p>World   of <a href="/">tests</a></p><noscript>fallback</noscript></body></html>`
	text := strings.Join(strings.Fields(stripTags(webBlockRe.ReplaceAllString(page, " "))), " ")
	if text != "Hello World of tests" {
		t.Fatal(text)
	}
}
