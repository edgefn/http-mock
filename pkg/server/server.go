package server

import (
	"bytes"
	cryptorand "crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/edgefn/http-mock/pkg/routes"
)

type Server struct {
	dataRoot      string
	routesPath    string
	routesSources routes.Sources

	mu     sync.RWMutex
	routes []routes.Route
}

func Load(dataRoot string, routesPath string) (*Server, error) {
	cfg, sources, err := routes.Load(dataRoot, routesPath)
	if err != nil {
		return nil, err
	}
	return &Server{
		dataRoot:      dataRoot,
		routesPath:    routesPath,
		routesSources: sources,
		routes:        cfg.Routes,
	}, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.reloadRoutesIfChanged()
	routesSnapshot := s.routesSnapshot()

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, fmt.Sprintf("read request body: %v", err), http.StatusBadRequest)
		return
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))

	var pathMatched bool
	var methodMatched bool
	for _, route := range routesSnapshot {
		if !route.MatchesPath(r.URL.Path) {
			continue
		}
		pathMatched = true
		if route.Method != r.Method {
			continue
		}
		methodMatched = true
		if !route.Allows(r, body) {
			continue
		}
		if err := serveRoute(w, r, route); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	if pathMatched && !methodMatched {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if pathMatched {
		http.Error(w, "mock route not matched", http.StatusNotFound)
		return
	}
	http.Error(w, "mock route not found", http.StatusNotFound)
}

func (s *Server) reloadRoutesIfChanged() {
	sources, err := routes.DiscoverSources(s.dataRoot, s.routesPath)
	if err != nil {
		log.Printf("http-mock reload routes discovery failed pattern=%q: %v", s.routesPath, err)
		return
	}

	s.mu.RLock()
	loadedFingerprint := s.routesSources.Fingerprint
	unchanged := sources.Fingerprint == loadedFingerprint
	s.mu.RUnlock()
	if unchanged {
		return
	}

	cfg, loadedSources, err := routes.Load(s.dataRoot, s.routesPath)
	if err != nil {
		log.Printf("http-mock reload routes failed pattern=%q: %v", s.routesPath, err)
		return
	}

	s.mu.Lock()
	if s.routesSources.Fingerprint != loadedFingerprint {
		s.mu.Unlock()
		return
	}
	s.routesSources = loadedSources
	s.routes = cfg.Routes
	s.mu.Unlock()
	log.Printf("http-mock reloaded routes pattern=%q files=%d", s.routesPath, len(loadedSources.Files))
}

func (s *Server) routesSnapshot() []routes.Route {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.routes
}

func serveRoute(w http.ResponseWriter, r *http.Request, route routes.Route) error {
	if ok := waitBeforeResponse(r, route); !ok {
		return nil
	}

	body, err := responseBody(route)
	if err != nil {
		return err
	}
	body = expandBodyVars(body, r)
	if route.ContentType != "" {
		w.Header().Set("Content-Type", route.ContentType)
	}
	for name, value := range route.Headers {
		w.Header().Set(name, value)
	}
	if !IsStreamContentType(route.ContentType) || (route.StreamDelayDuration() <= 0 && !containsSleepDirective(body)) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	}
	w.WriteHeader(route.StatusCode)
	if IsStreamContentType(route.ContentType) && (route.StreamDelayDuration() > 0 || containsSleepDirective(body)) {
		return writeStreamBody(w, r, body, route.StreamDelayDuration())
	}
	_, err = w.Write(body)
	return err
}

func waitBeforeResponse(r *http.Request, route routes.Route) bool {
	delay := route.DelayDuration() + randomDelay(route)
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-r.Context().Done():
		return false
	}
}

func randomDelay(route routes.Route) time.Duration {
	min, max, ok := route.RandomDelayRange()
	if !ok {
		return 0
	}
	if max <= min {
		return min
	}
	return min + time.Duration(rand.Int63n(int64(max-min)+1))
}

func responseBody(route routes.Route) ([]byte, error) {
	if body, ok := route.InlineBody(); ok {
		return []byte(body), nil
	}
	return os.ReadFile(route.ResponsePath())
}

// expandBodyVars replaces template placeholders in body:
//   - {{uuid}}: a fresh UUID v4 on each call
//   - {{path_last}}: the last path segment of the request URL (e.g. the task ID
//     in /api/v3/.../tasks/{id}), enabling GET fixtures to echo back the ID
//     that the caller received from a prior create response
func expandBodyVars(body []byte, r *http.Request) []byte {
	if bytes.Contains(body, []byte("{{uuid}}")) {
		body = bytes.ReplaceAll(body, []byte("{{uuid}}"), []byte(newUUID()))
	}
	if bytes.Contains(body, []byte("{{path_last}}")) {
		path := strings.TrimRight(r.URL.Path, "/")
		last := path[strings.LastIndexByte(path, '/')+1:]
		// JSON-encode the segment so characters like '"' and '\' don't break the
		// surrounding JSON template. Marshal never errors for a valid Go string;
		// strip the outer quotes since the placeholder sits inside "..." already.
		quoted, _ := json.Marshal(last)
		body = bytes.ReplaceAll(body, []byte("{{path_last}}"), quoted[1:len(quoted)-1])
	}
	return body
}

func newUUID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		u1, u2 := rand.Uint64(), rand.Uint64()
		for i := range 8 {
			b[i] = byte(u1 >> (i * 8))
			b[i+8] = byte(u2 >> (i * 8))
		}
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant bits
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func writeStreamBody(w http.ResponseWriter, r *http.Request, body []byte, delay time.Duration) error {
	flusher, _ := w.(http.Flusher)
	chunks := bytes.SplitAfter(body, []byte("\n\n"))
	for i, chunk := range chunks {
		if len(chunk) == 0 {
			continue
		}
		parts, sleeps := extractSleepDirectives(chunk)

		// stream_delay fires between every chunk regardless of sleep directives.
		if i > 0 && delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
				timer.Stop()
			case <-r.Context().Done():
				timer.Stop()
				return nil
			}
		}

		// Write parts interleaved with their sleep durations.
		for j, part := range parts {
			if j > 0 {
				timer := time.NewTimer(sleeps[j-1])
				select {
				case <-timer.C:
					timer.Stop()
				case <-r.Context().Done():
					timer.Stop()
					return nil
				}
			}
			if len(part) > 0 {
				if _, err := w.Write(part); err != nil {
					return err
				}
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	return nil
}

// sleepDirectiveRe matches {{sleep <duration>}} placeholders anywhere in a chunk.
// The capture group holds the raw duration string passed to time.ParseDuration.
var sleepDirectiveRe = regexp.MustCompile(`\{\{sleep ([^}]+)\}\}`)

// extractSleepDirectives splits chunk at each valid {{sleep <duration>}} directive,
// returning N+1 content parts and N sleep durations. Only directives at a line
// boundary (at chunk start or immediately after '\n') are consumed; mid-line
// occurrences (e.g. inside a JSON string value) are left as literal text.
// Directives with an invalid duration are also left as literal text.
// chunk is a \n\n-terminated blob from bytes.SplitAfter.
//
// Supported placements:
//   - Directive in its own \n\n-delimited chunk (between events). bytes.SplitAfter
//     isolates it at chunk position 0 (m[0]==0). The own-line rule also consumes
//     the trailing '\n', leaving the second '\n' of the \n\n separator, which the
//     SSE client receives as an empty event dispatch:
//     data: event1\n\n{{sleep 2s}}\n\ndata: event2\n\n
//   - Directive at the start of a line (\n{{sleep 2s}}<field>) with content
//     immediately following on the same line and no trailing '\n' after the
//     directive. The next SSE field is written after the sleep with no spurious
//     \n\n boundary:
//     data: part1\n{{sleep 2s}}data: part2\n\n
//
// Not supported: directive on its own line inside a chunk (\n{{sleep dur}}\n).
// This satisfies the line-boundary condition (chunk[m[0]-1]=='\n') so the code
// will consume it, but streaming semantics are not well-defined (partial event
// writes interleaved with sleeps). Use the own-chunk placement instead.
//
// Not matched: directive preceded by non-'\n' content (not at a line boundary),
// such as one that appears inside a JSON string value:
//
//	data: {"key": "{{sleep 2s}} value"}\n\n  ← '{{' preceded by '"', not '\n'
//
// A directive at a line boundary is matched even when the surrounding SSE data
// is JSON (e.g. \n{{sleep 2s}}data: {"delta":"text"} is a valid placement).
func extractSleepDirectives(chunk []byte) (parts [][]byte, sleeps []time.Duration) {
	matches := sleepDirectiveRe.FindAllSubmatchIndex(chunk, -1)
	if len(matches) == 0 {
		return [][]byte{chunk}, nil
	}
	var current []byte
	prev := 0
	for _, m := range matches {
		// Only consume directives at a line boundary (chunk start or after '\n').
		// e.g. "{{sleep 2s}}..."              → m[0]==0            → consumed
		//      "data: hello\n{{sleep 2s}}..." → chunk[m[0]-1]=='\n' → consumed
		//      "data: {\"k\":\"{{sleep 2s}}\"}" → chunk[m[0]-1]=='"' → left as literal
		if m[0] > 0 && chunk[m[0]-1] != '\n' {
			current = append(current, chunk[prev:m[1]]...)
			prev = m[1]
			continue
		}
		durStr := string(chunk[m[2]:m[3]])
		d, err := time.ParseDuration(durStr)
		if err != nil || d < 0 {
			// Invalid directive: absorb into the current part as literal text.
			current = append(current, chunk[prev:m[1]]...)
			prev = m[1]
			continue
		}
		current = append(current, chunk[prev:m[0]]...)
		parts = append(parts, current)
		sleeps = append(sleeps, d)
		current = nil
		prev = m[1]
		// If the directive occupied its own line, consume the trailing '\n' so the
		// preceding '\n' (end of the previous field line) does not pair with it to
		// form a spurious '\n\n' SSE event boundary.
		// e.g. chunk "data: a\n{{sleep 2s}}\ndata: b\n\n":
		//   without: last appended part ends '\n', remaining starts '\n' → "data: a\n\ndata: b\n\n" (two events)
		//   with:    prev skips the trailing '\n' → remaining is "data: b\n\n" (one event)
		if prev < len(chunk) && chunk[prev] == '\n' {
			prev++
		}
	}
	parts = append(parts, append(current, chunk[prev:]...))
	return parts, sleeps
}

// containsSleepDirective reports whether body contains at least one {{sleep}}
// directive, used to route into writeStreamBody even when stream_delay is 0.
func containsSleepDirective(body []byte) bool {
	return bytes.Contains(body, []byte("{{sleep "))
}

func IsStreamContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream")
}
