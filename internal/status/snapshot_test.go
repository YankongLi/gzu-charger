package status

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStationKeepsOperatorIssuePrivate(t *testing.T) {
	s := Station{State: "error", Issue: Issue429, FailureReason: Issue429.Reason()}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), string(Issue429)) || !strings.Contains(string(raw), `"failure_reason":"rate_limited"`) {
		t.Fatalf("unexpected public diagnostics: %s", raw)
	}
}
