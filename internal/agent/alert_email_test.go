package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

func TestDrainAgentAlertEmailsReportsUnavailableDatabase(t *testing.T) {
	requests := []types.AgentAlertEmailRequest{
		{ID: "list", Kind: types.AgentAlertEmailConfigs},
		{ID: "test", Kind: types.AgentAlertEmailTest},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/alert-emails" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("unexpected Agent request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": requests})
		case http.MethodPut:
			var report struct{ Results []types.AgentAlertEmailResult }
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil || len(report.Results) != 1 || len(requests) == 0 {
				t.Errorf("expected one result per report: %+v, %v", report, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			result := report.Results[0]
			if result.ID != requests[0].ID || result.OK || !strings.Contains(result.Error, "本地数据库不可用") {
				t.Errorf("unexpected result: %+v", result)
			}
			requests = requests[1:]
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	if err := drainAgentAlertEmails(t.Context(), server.Client(), server.URL, "test", "agent_local", nil); err != nil {
		t.Fatal(err)
	}
}
