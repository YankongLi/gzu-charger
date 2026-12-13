package monitor

import (
	"net/http"
	"testing"

	"gzu-charge-monitor/internal/status"
)

func TestAdminCollectionReportsForbiddenWithoutExpiringSession(t *testing.T) {
	m, _ := mockMonitor(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
	m.collect(t.Context())
	v := m.CollectionView(false)
	if v.State != "failed" || len(v.Slots) != 3 || v.Slots[0].State != "failed" || v.Slots[0].Detail != string(status.Issue403) {
		t.Fatalf("unexpected view: %+v", v)
	}
}
