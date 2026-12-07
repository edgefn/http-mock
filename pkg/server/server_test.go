package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServer_ServesJSONSSEAndBinary(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /v1/chat/completions
    method: POST
    match:
      json_path: stream
      equals: "true"
    response_file: responses/chat.sse
    content_type: text/event-stream
  - path: /v1/chat/completions
    method: POST
    response_file: responses/chat.json
    content_type: application/json
  - path: /v1/audio/speech
    method: POST
    response_file: responses/audio.mp3
    content_type: audio/mpeg
  - path: /v1beta/models/{model}:generateContent
    method: POST
    response_file: v1beta/models/{model}:generateContent/text_mock.json
    content_type: application/json
  - path: /v1beta/models/{model}:streamGenerateContent
    method: POST
    match:
      query: alt
      equals: sse
    response_file: v1beta/models/{model}:streamGenerateContent/text_mock.sse
    content_type: text/event-stream
`)
	writeFile(t, filepath.Join(dataRoot, "responses", "chat.sse"), "data: hello\n\ndata: [DONE]\n\n")
	writeFile(t, filepath.Join(dataRoot, "responses", "chat.json"), `{"reply":"ok"}`)
	writeBinary(t, filepath.Join(dataRoot, "responses", "audio.mp3"), []byte{0x01, 0x02, 0x03})
	writeFile(t, filepath.Join(dataRoot, "v1beta", "models", "{model}:generateContent", "text_mock.json"), `{"candidates":[{"content":{"parts":[{"text":"hello from gemini"}]}}]}`)
	writeFile(t, filepath.Join(dataRoot, "v1beta", "models", "{model}:streamGenerateContent", "text_mock.sse"), `data: {"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}

`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":false}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"reply":"ok"}` {
		t.Fatalf("unexpected chat response code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("unexpected sse response code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(`{"input":"hi"}`))
	srv.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	if got := rec.Body.Bytes(); len(got) != 3 || got[0] != 0x01 {
		t.Fatalf("unexpected audio bytes: %v", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", strings.NewReader(`{"contents":[]}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello from gemini") {
		t.Fatalf("unexpected gemini response code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[]}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data:") {
		t.Fatalf("unexpected gemini stream response code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent", strings.NewReader(`{"contents":[]}`))
	srv.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusNotFound; got != want {
		t.Fatalf("gemini stream without alt code=%d want=%d", got, want)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":"maybe"}`))
	srv.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("fallback code=%d want=%d", got, want)
	}
}

func TestServer_ReloadsRoutesWhenFileChanges(t *testing.T) {
	dataRoot := t.TempDir()
	routesPath := filepath.Join(dataRoot, "routes.yaml")
	writeFile(t, routesPath, `
routes:
  - path: /v1/responses
    method: POST
    response_file: responses/ok.json
    content_type: application/json
`)
	writeFile(t, filepath.Join(dataRoot, "responses", "ok.json"), `{"reply":"ok"}`)
	writeFile(t, filepath.Join(dataRoot, "responses", "error.json"), `{"error":"retry later"}`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	srv.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("initial code=%d want=%d", got, want)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"reply":"ok"}` {
		t.Fatalf("initial body=%q", got)
	}

	writeFile(t, routesPath, `
routes:
  - path: /v1/responses
    method: POST
    response_file: responses/error.json
    content_type: application/json
    status_code: 503
`)
	forceModTime(t, routesPath, time.Now().Add(2*time.Second))

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	srv.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusServiceUnavailable; got != want {
		t.Fatalf("reloaded code=%d want=%d", got, want)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"retry later"}` {
		t.Fatalf("reloaded body=%q", got)
	}
}

func TestServer_ReloadsGlobRoutesWhenFragmentsChange(t *testing.T) {
	dataRoot := t.TempDir()
	routesDir := filepath.Join(dataRoot, "routes")
	firstPath := filepath.Join(routesDir, "10-first.yaml")
	writeFile(t, firstPath, `
routes:
  - path: /first
    body_inline: first
`)

	srv, err := Load(dataRoot, "routes/*.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	assertRouteBody(t, srv, "/first", http.StatusOK, "first")

	writeFile(t, firstPath, `
routes:
  - path: /first
    body_inline: updated
`)
	forceModTime(t, firstPath, time.Now().Add(2*time.Second))
	assertRouteBody(t, srv, "/first", http.StatusOK, "updated")

	secondPath := filepath.Join(routesDir, "20-second.yaml")
	writeFile(t, secondPath, `
routes:
  - path: /second
    body_inline: second
`)
	assertRouteBody(t, srv, "/second", http.StatusOK, "second")

	if err := os.Remove(secondPath); err != nil {
		t.Fatalf("Remove(%s): %v", secondPath, err)
	}
	assertRouteBody(t, srv, "/second", http.StatusNotFound, "mock route not found\n")
}

func TestServer_KeepsGlobRoutesWhenReloadFails(t *testing.T) {
	dataRoot := t.TempDir()
	routesPath := filepath.Join(dataRoot, "routes", "10-routes.yaml")
	writeFile(t, routesPath, `
routes:
  - path: /ok
    body_inline: ok
`)

	srv, err := Load(dataRoot, "routes/*.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	writeFile(t, routesPath, "routes: invalid\n")
	forceModTime(t, routesPath, time.Now().Add(2*time.Second))
	assertRouteBody(t, srv, "/ok", http.StatusOK, "ok")
}

func assertRouteBody(t *testing.T, srv *Server, path string, wantStatus int, wantBody string) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if got := rec.Code; got != wantStatus {
		t.Fatalf("%s status=%d want=%d body=%q", path, got, wantStatus, rec.Body.String())
	}
	if got := rec.Body.String(); got != wantBody {
		t.Fatalf("%s body=%q want=%q", path, got, wantBody)
	}
}

func TestServer_KeepsPreviousRoutesWhenReloadFails(t *testing.T) {
	dataRoot := t.TempDir()
	routesPath := filepath.Join(dataRoot, "routes.yaml")
	writeFile(t, routesPath, `
routes:
  - path: /v1/responses
    method: POST
    response_file: responses/ok.json
    content_type: application/json
`)
	writeFile(t, filepath.Join(dataRoot, "responses", "ok.json"), `{"reply":"ok"}`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	writeFile(t, routesPath, `
routes:
  - path: /v1/responses
    method: POST
    response_file: responses/missing.json
    content_type: application/json
    status_code: 503
`)
	forceModTime(t, routesPath, time.Now().Add(2*time.Second))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	srv.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code after failed reload=%d want=%d", got, want)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"reply":"ok"}` {
		t.Fatalf("body after failed reload=%q", got)
	}
}

func TestServer_ResponseBehaviorFields(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /slow-inline
    method: GET
    body_inline: '{"ok":true}'
    content_type: application/json
    headers:
      X-Mock-Case: slow-inline
    delay: 15ms
    random_delay:
      min: 10ms
      max: 10ms
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/slow-inline", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"ok":true}` {
		t.Fatalf("body=%q want inline body", got)
	}
	if got := rec.Header().Get("X-Mock-Case"); got != "slow-inline" {
		t.Fatalf("X-Mock-Case=%q want slow-inline", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type=%q want application/json", got)
	}
	if elapsed < 25*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 25ms", elapsed)
	}
}

func TestServer_StreamDelayWritesSSEChunks(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /stream
    method: GET
    body_inline: |
      data: one

      data: two

    content_type: text/event-stream
    stream_delay: 20ms
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	if got := rec.Header().Get("Content-Length"); got != "" {
		t.Fatalf("Content-Length=%q want empty for delayed stream", got)
	}
	if got := rec.Body.String(); !strings.Contains(got, "data: one") || !strings.Contains(got, "data: two") {
		t.Fatalf("body=%q want both stream events", got)
	}
	if elapsed < 20*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 20ms", elapsed)
	}
	if !rec.Flushed {
		t.Fatalf("recorder should be flushed for delayed stream")
	}
}

func TestServer_UUIDTemplateProducesUniqueIDs(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /tasks
    method: POST
    body_inline: '{"id":"{{uuid}}","status":"queued"}'
    content_type: application/json
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	extractID := func() string {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/tasks", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d want 200", rec.Code)
		}
		body := rec.Body.String()
		// body_inline literal {{uuid}} must not appear in the output
		if strings.Contains(body, "{{uuid}}") {
			t.Fatalf("{{uuid}} was not expanded: %s", body)
		}
		// extract the id value between the first pair of quotes after "id":"
		const prefix = `"id":"`
		start := strings.Index(body, prefix)
		if start < 0 {
			t.Fatalf("id field not found in body: %s", body)
		}
		rest := body[start+len(prefix):]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			t.Fatalf("id value not terminated: %s", body)
		}
		return rest[:end]
	}

	id1 := extractID()
	id2 := extractID()
	if id1 == id2 {
		t.Fatalf("{{uuid}} produced the same id on two calls: %s", id1)
	}
}

func TestServer_PathLastTemplateEchoesLastSegment(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /tasks/{task_id}
    method: GET
    body_inline: '{"id":"{{path_last}}","status":"running"}'
    content_type: application/json
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks/abc-123", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d want 200", rec.Code)
	}
	if got, want := strings.TrimSpace(rec.Body.String()), `{"id":"abc-123","status":"running"}`; got != want {
		t.Fatalf("body=%q want %q", got, want)
	}

	// A different ID in the URL must produce a different id in the response.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks/xyz-456", nil))
	if got, want := strings.TrimSpace(rec.Body.String()), `{"id":"xyz-456","status":"running"}`; got != want {
		t.Fatalf("body=%q want %q", got, want)
	}

	// Segment containing '"' (%22): must be JSON-escaped so the body remains valid JSON.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks/a%22b", nil))
	if got, want := strings.TrimSpace(rec.Body.String()), `{"id":"a\"b","status":"running"}`; got != want {
		t.Fatalf(`quote-in-id body=%q want %q`, got, want)
	}

	// Segment containing '\' (%5C): must be escaped as '\\', not interpreted as a JSON escape.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tasks/a%5Cb", nil))
	if got, want := strings.TrimSpace(rec.Body.String()), `{"id":"a\\b","status":"running"}`; got != want {
		t.Fatalf(`backslash-in-id body=%q want %q`, got, want)
	}
}

func TestServer_SleepDirectiveInStream(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /stream
    method: GET
    body_inline: |
      {{sleep 20ms}}

      data: one

      {{sleep 20ms}}

      data: two

    content_type: text/event-stream
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	if got := rec.Header().Get("Content-Length"); got != "" {
		t.Fatalf("Content-Length=%q want empty for sleep-directive stream", got)
	}
	body := rec.Body.String()
	if strings.Contains(body, "{{sleep") {
		t.Fatalf("sleep directive must not appear in response body, got %q", body)
	}
	if !strings.Contains(body, "data: one") || !strings.Contains(body, "data: two") {
		t.Fatalf("expected both data events in body, got %q", body)
	}
	if elapsed < 35*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 35ms (two 20ms sleep directives)", elapsed)
	}
}

// TestServer_SleepDirective_FirstLine_ExtractsSleep verifies that {{sleep}} as
// the first line of an event (followed by a data line) is extracted: directive
// stripped, sleep applied, remaining content written.
func TestServer_SleepDirective_FirstLine_ExtractsSleep(t *testing.T) {
	dataRoot := t.TempDir()
	// YAML block scalar produces:
	//   {{sleep 20ms}}\ndata: hello\n\n
	// extractSleepDirectives strips {{sleep 20ms}}, stripped="\ndata: hello\n\n".
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /stream
    method: GET
    body_inline: |
      {{sleep 20ms}}
      data: hello

    content_type: text/event-stream
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	body := rec.Body.String()
	if strings.Contains(body, "{{sleep") {
		t.Fatalf("sleep directive must be stripped from output, got %q", body)
	}
	if !strings.Contains(body, "data: hello") {
		t.Fatalf("expected data line in body, got %q", body)
	}
	if elapsed < 15*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 15ms (20ms sleep extracted)", elapsed)
	}
}

// TestServer_SleepDirective_AfterDoneEvent verifies that a {{sleep}} directive
// placed after data: [DONE] is consumed as a directive (sleeps, not written).
func TestServer_SleepDirective_AfterDoneEvent(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /stream
    method: GET
    body_inline: |
      data: [DONE]

      {{sleep 20ms}}

    content_type: text/event-stream
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	body := rec.Body.String()
	if strings.Contains(body, "{{sleep") {
		t.Fatalf("sleep directive must not appear in response body, got %q", body)
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("expected [DONE] event in body, got %q", body)
	}
	if elapsed < 15*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 15ms (20ms sleep after [DONE])", elapsed)
	}
}

func TestServer_SleepDirectiveMixedWithStreamDelay(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /stream
    method: GET
    body_inline: |
      data: one

      {{sleep 20ms}}

      data: two

      data: three

    content_type: text/event-stream
    stream_delay: 20ms
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	body := rec.Body.String()
	if strings.Contains(body, "{{sleep") {
		t.Fatalf("sleep directive must not appear in response body, got %q", body)
	}
	if !strings.Contains(body, "data: one") || !strings.Contains(body, "data: two") || !strings.Contains(body, "data: three") {
		t.Fatalf("expected all three data events in body, got %q", body)
	}
	// stream_delay fires before "data: one"→"data: two" is replaced by sleep directive (20ms),
	// then stream_delay fires again before "data: three" (20ms). Total >= 40ms.
	if elapsed < 35*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 35ms", elapsed)
	}
}

func TestExtractSleepDirectives(t *testing.T) {
	tests := []struct {
		name         string
		chunk        string
		wantCombined string
		wantSleeps   []time.Duration
	}{
		{
			name:         "no directives",
			chunk:        "data: hello\n\n",
			wantCombined: "data: hello\n\n",
			wantSleeps:   nil,
		},
		{
			// Not a supported placement (mid-event), but documents current behavior:
			// directive is consumed and trailing '\n' eaten so no spurious \n\n split.
			name:         "directive on own line within event (unsupported, impl-defined)",
			chunk:        "data: part1\n{{sleep 20ms}}\ndata: part2\n\n",
			wantCombined: "data: part1\ndata: part2\n\n",
			wantSleeps:   []time.Duration{20 * time.Millisecond},
		},
		{
			name:         "directive at chunk start consumed with trailing newline",
			chunk:        "{{sleep 20ms}}\ndata: hello\n\n",
			wantCombined: "data: hello\n\n",
			wantSleeps:   []time.Duration{20 * time.Millisecond},
		},
		{
			name:         "directive after newline with no trailing newline (between field lines)",
			chunk:        "data: part1\n{{sleep 20ms}}data: part2\n\n",
			wantCombined: "data: part1\ndata: part2\n\n",
			wantSleeps:   []time.Duration{20 * time.Millisecond},
		},
		{
			// Mid-line inside a JSON string value → consumed, splits the line.
			name:         "directive mid-line inside JSON string consumed",
			chunk:        "data: {\"key\": \"{{sleep 20ms}} value\"}\n\n",
			wantCombined: "data: {\"key\": \" value\"}\n\n",
			wantSleeps:   []time.Duration{20 * time.Millisecond},
		},
		{
			// At a line boundary even though the surrounding data is JSON.
			name:         "directive at line boundary before JSON data consumed",
			chunk:        "data: {\"delta\":\"part1\"}\n{{sleep 20ms}}data: {\"delta\":\"part2\"}\n\n",
			wantCombined: "data: {\"delta\":\"part1\"}\ndata: {\"delta\":\"part2\"}\n\n",
			wantSleeps:   []time.Duration{20 * time.Millisecond},
		},
		{
			name:         "invalid duration at line boundary left as literal",
			chunk:        "data: prefix\n{{sleep INVALID}}\ndata: suffix\n\n",
			wantCombined: "data: prefix\n{{sleep INVALID}}\ndata: suffix\n\n",
			wantSleeps:   nil,
		},
		{
			name:         "multiple directives on own lines",
			chunk:        "data: a\n{{sleep 10ms}}\ndata: b\n{{sleep 20ms}}\ndata: c\n\n",
			wantCombined: "data: a\ndata: b\ndata: c\n\n",
			wantSleeps:   []time.Duration{10 * time.Millisecond, 20 * time.Millisecond},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parts, sleeps := extractSleepDirectives([]byte(tc.chunk))
			combined := string(bytes.Join(parts, nil))
			if combined != tc.wantCombined {
				t.Fatalf("combined=%q want %q", combined, tc.wantCombined)
			}
			if len(sleeps) != len(tc.wantSleeps) {
				t.Fatalf("len(sleeps)=%d want %d: %v", len(sleeps), len(tc.wantSleeps), sleeps)
			}
			for i, s := range sleeps {
				if s != tc.wantSleeps[i] {
					t.Fatalf("sleeps[%d]=%v want %v", i, s, tc.wantSleeps[i])
				}
			}
		})
	}
}

// TestServer_SleepDirective_BetweenEvents verifies two supported sleep placements:
// a directive in its own \n\n-delimited chunk between events, and a directive
// inline inside a JSON string value. Both must be stripped and both sleeps must fire.
//
// Exact byte output (chunks written in order, \n shown literally):
//
//	chunk 0 → "data: {\"delta\":\"hello\"}\n\n"      (written immediately)
//	chunk 1 → "\n"                                    (one residual byte after directive+\n stripped)
//	chunk 2 → "data: {\"delta\":\"Hello"              (before 20ms sleep)
//	           " world\"}\n\n"                        (after sleep)
//	chunk 3 → "data: [DONE]\n\n"                      (YAML '|+' keep chomping preserves trailing blank)
//
// Combined body: "data: {\"delta\":\"hello\"}\n\n\ndata: {\"delta\":\"Hello world\"}\n\ndata: [DONE]\n\n"
//
// The residual '\n' from chunk 1 opens a blank-line dispatch cycle with an empty
// data buffer; spec-compliant SSE clients discard it without firing an event.
// So the client sees exactly 3 events, not 4.
func TestServer_SleepDirective_BetweenEvents(t *testing.T) {
	dataRoot := t.TempDir()
	writeFile(t, filepath.Join(dataRoot, "routes.yaml"), `
routes:
  - path: /stream
    method: GET
    body_inline: |+
      data: {"delta":"hello"}

      {{sleep 20ms}}

      data: {"delta":"Hello{{sleep 20ms}} world"}

      data: [DONE]

    content_type: text/event-stream
`)

	srv, err := Load(dataRoot, "routes.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	start := time.Now()
	srv.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("code=%d want=%d", got, want)
	}
	if got := rec.Header().Get("Content-Length"); got != "" {
		t.Fatalf("Content-Length=%q want empty for sleep-directive stream", got)
	}
	body := rec.Body.String()

	// Exact byte sequence: sleep chunk leaves one residual '\n', so three consecutive
	// newlines appear between the first and second events. The final \n\n terminates
	// [DONE] as a proper event (|+ keeps the trailing blank line from the YAML).
	wantBody := "data: {\"delta\":\"hello\"}\n\n\ndata: {\"delta\":\"Hello world\"}\n\ndata: [DONE]\n\n"
	if body != wantBody {
		t.Fatalf("body =\n%q\nwant\n%q", body, wantBody)
	}
	// SSE event sequence: 3 events (the extra blank line is a no-op per spec).
	// parseSSEDataEvents does NOT flush on EOF, so [DONE] is dispatched only by
	// its terminating blank line — confirming standard SSE client behavior.
	wantEvents := []string{`{"delta":"hello"}`, `{"delta":"Hello world"}`, `[DONE]`}
	if gotEvents := parseSSEDataEvents(body); !equalStringSlice(gotEvents, wantEvents) {
		t.Fatalf("SSE events = %v\nwant       %v", gotEvents, wantEvents)
	}
	// Both 20ms sleeps must have fired.
	if elapsed < 35*time.Millisecond {
		t.Fatalf("elapsed=%s want at least 35ms (two 20ms sleeps)", elapsed)
	}
}

// parseSSEDataEvents parses a text/event-stream body and returns the data
// payload of each dispatched event in order. Per SSE spec §9.2.6:
//   - A blank line dispatches the accumulated data buffer as an event.
//   - A blank line with an empty buffer is silently discarded.
//   - Buffered data at EOF is NOT dispatched (no EOF flush), mirroring
//     standard SSE client behavior. Fixtures must end with \n\n so the
//     last event is properly terminated and dispatched before EOF.
//
// Only "data:" fields are considered; other fields (event:, id:, etc.) are
// ignored for simplicity.
func parseSSEDataEvents(body string) []string {
	var events []string
	var buf []string
	for _, line := range strings.Split(body, "\n") {
		if line == "" {
			if len(buf) > 0 {
				events = append(events, strings.Join(buf, "\n"))
				buf = nil
			}
		} else if after, ok := strings.CutPrefix(line, "data:"); ok {
			buf = append(buf, strings.TrimPrefix(after, " "))
		}
	}
	// No EOF flush: a spec-compliant client only dispatches on blank lines.
	return events
}

func equalStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, []byte(strings.TrimLeft(content, "\n")), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func writeBinary(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func forceModTime(t *testing.T, path string, modTime time.Time) {
	t.Helper()
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("Chtimes(%s): %v", path, err)
	}
}
