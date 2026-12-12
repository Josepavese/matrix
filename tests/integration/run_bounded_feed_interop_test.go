package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/providers/matrixapi"
)

// TestInteropBoundedEventProjectionKeepsOrderAndFinal is issue #47's
// acceptance: a bounded reader receives the attributed large observation and
// then the original public final and terminal state in order, even when the
// full diagnostic event would exceed its response budget - while the default
// feed remains the diagnostic surface.
func TestInteropBoundedEventProjectionKeepsOrderAndFinal(t *testing.T) {
	stack := newModelStack(t)
	defer stack.server.Close()
	workspace := t.TempDir()

	result := httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "bounded.channel",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "__BOUNDED_FEED_TEST__",
	})
	runID, _ := result["run_id"].(string)
	output, _ := result["output"].(string)
	if !strings.Contains(output, "bounded-feed-final") {
		t.Fatalf("the run must complete with its public answer, got %q", output)
	}

	// The bounded feed: every projected event under the documented ceiling,
	// and the whole page under a response budget a reader can hold.
	var bounded struct {
		Projection string                  `json:"projection"`
		Events     []runtrace.BoundedEvent `json:"events"`
		NextCursor string                  `json:"next_cursor"`
	}
	if status := getJSON(t, stack.server.URL+matrixapi.RunResourcePrefixV1+runID+"/events?projection=bounded", &bounded); status != 200 {
		t.Fatalf("bounded feed status=%d", status)
	}
	if bounded.Projection != "bounded" || len(bounded.Events) == 0 {
		t.Fatalf("the bounded projection must be explicit and populated: %+v", bounded)
	}
	total := 0
	sawObservation, sawFinal := false, false
	for _, event := range bounded.Events {
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > runtrace.MaxBoundedEventBytes {
			t.Fatalf("projected event exceeds the documented ceiling: %d bytes (%s)", len(encoded), event.Kind)
		}
		total += len(encoded)
		if event.Kind == "agent.thought.delta" {
			sawObservation = true
			if event.OmittedBytes == 0 {
				t.Fatalf("the diagnostic payload must be accounted as omitted: %+v", event)
			}
			// The full content stays reachable: the digest attests it and
			// the opaque event ID is the explicit continuation into the
			// default feed (after=<previous event ID>&limit=1).
			if event.ContentDigest == "" || event.ID == "" || event.Sequence == 0 {
				t.Fatalf("the full content must stay reachable by reference: %+v", event)
			}
			// The documented continuation resolves: rereading past the large
			// observation by its own event ID returns the next event.
			page := httpEvents(t, stack.server.URL, runID, "after="+event.ID+"&limit=1")
			if !strings.Contains(page, "bounded-feed-final") {
				t.Fatalf("the opaque event ID must continue into the default feed: %s", page)
			}
		}
		// The original public final and the terminal state come after the
		// observation, in order, with their text intact.
		if event.Kind == "agent.message.delta" && strings.Contains(event.Message, "bounded-feed-final") {
			if !sawObservation {
				t.Fatal("the observation must be readable before the final")
			}
			sawFinal = true
		}
		if event.Kind == "run.completed" && !sawFinal {
			t.Fatalf("the terminal state must follow the public final: %+v", bounded.Events)
		}
	}
	if !sawObservation || !sawFinal {
		t.Fatalf("the bounded feed must carry the observation and the final: %+v", bounded.Events)
	}
	if total > 4*runtrace.MaxBoundedEventBytes {
		t.Fatalf("the bounded page must fit a response budget, got %d bytes", total)
	}

	// The default feed remains the diagnostic surface: the full payload is
	// still there for a reader that wants it.
	var full struct {
		Events []runtrace.Event `json:"events"`
	}
	if status := getJSON(t, stack.server.URL+matrixapi.RunResourcePrefixV1+runID+"/events", &full); status != 200 {
		t.Fatalf("full feed status=%d", status)
	}
	found := false
	for _, event := range full.Events {
		encoded, _ := json.Marshal(event)
		if len(encoded) > runtrace.MaxBoundedEventBytes {
			found = true
		}
	}
	if !found {
		t.Fatal("the diagnostic event must remain available in the full feed")
	}
}

// getJSON reads one JSON resource and returns its HTTP status.
func getJSON(t *testing.T, url string, result interface{}) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		t.Fatalf("decode %s status=%d: %v", url, resp.StatusCode, err)
	}
	return resp.StatusCode
}

// httpEvents reads the default event feed with one documented continuation
// query and returns the raw page body.
func httpEvents(t *testing.T, baseURL, runID, query string) string {
	t.Helper()
	resp, err := http.Get(baseURL + "/v1/runs/" + runID + "/events?" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := make([]byte, 8<<20)
	n, _ := resp.Body.Read(body)
	return string(body[:n])
}
