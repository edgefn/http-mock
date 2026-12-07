package routes

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// sseFixtureDataRoot returns the path to the http-mock-data directory relative
// to the package under test, skipping the test if the submodule is not present.
func sseFixtureDataRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join("..", "..", "..", "http-mock-data")
	if _, err := os.Stat(root); err != nil {
		t.Skipf("http-mock-data not found (submodule not initialized): %v", err)
	}
	return root
}

var sleepDirectiveRE = regexp.MustCompile(`\{\{sleep[^}]*\}\}`)

// stripSleepDirectives removes all {{sleep ...}} placeholders from raw SSE
// fixture bytes, leaving only the byte sequence that an SSE client would see.
func stripSleepDirectives(b []byte) []byte {
	return sleepDirectiveRE.ReplaceAll(b, nil)
}

// TestSleepSSEFixtures_ProperTermination verifies that each sleep-related SSE
// fixture, after stripping {{sleep}} directives, ends with the \n\n that
// terminates its final SSE event.  A missing trailing blank line means the
// last event (data: [DONE]) is never dispatched by a conforming SSE client.
//
// Also asserts each fixture contains data: [DONE] so the stream has an
// explicit terminal event.
func TestSleepSSEFixtures_ProperTermination(t *testing.T) {
	dataRoot := sseFixtureDataRoot(t)

	fixtures := []string{
		"v1/chat/completions/sleep_mid_event_mock.sse",
		"v1/chat/completions/sleep_before_first_event_mock.sse",
		"v1/chat/completions/sleep_between_events_mock.sse",
		"v1/chat/completions/sleep_after_done_mock.sse",
		"v1/chat/completions/sleep_inline_mock.sse",
	}

	for _, rel := range fixtures {
		rel := rel
		t.Run(rel, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(dataRoot, rel))
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			clean := stripSleepDirectives(raw)

			if !bytes.HasSuffix(clean, []byte("\n\n")) {
				t.Errorf("fixture does not end with \\n\\n — final SSE event will not be dispatched by a conforming client")
			}
			if !bytes.Contains(clean, []byte("data: [DONE]")) {
				t.Errorf("fixture missing data: [DONE] terminal event")
			}
			// Verify the [DONE] line itself is followed by \n\n (not truncated).
			if !bytes.Contains(clean, []byte("data: [DONE]\n\n")) {
				t.Errorf("data: [DONE] is not followed by \\n\\n — terminal event is not properly closed")
			}
		})
	}
}
