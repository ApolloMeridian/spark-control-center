package sqlquery

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEngineExceptionDetails(t *testing.T) {
	for _, test := range []struct {
		json, class, summary string
	}{
		{`{"exception":{"message":"Exception wrapping SQL","cause":{"message":"org.apache.iceberg.exceptions.NamespaceNotEmptyException: Namespace example is not empty"}}}`,
			"NamespaceNotEmptyException", "Namespace example is not empty"},
		{`{"exception":"org.apache.spark.sql.AnalysisException: [TABLE_OR_VIEW_ALREADY_EXISTS] Cannot create table because it already exists.\n\tat stack"}`,
			"TABLE_OR_VIEW_ALREADY_EXISTS", "Cannot create table because it already exists."},
		{`{"exception":{"message":"Authorization: Bearer fake-bearer-token","cause":{"message":"java.lang.IllegalArgumentException: invalid token=fixture-access-value"}}}`,
			"IllegalArgumentException", "invalid token=[REDACTED]"},
		{`{"exception":"org.apache.kyuubi.KyuubiSQLException: Error operating ExecuteStatement: org.apache.iceberg.exceptions.NamespaceNotEmptyException: Namespace example is not empty"}`,
			"NamespaceNotEmptyException", "Namespace example is not empty"},
		{`{"exception":"[WARN] outer warning\nCaused by: java.lang.IllegalArgumentException: invalid setting [REDACTED]"}`,
			"IllegalArgumentException", "invalid setting [REDACTED]"},
	} {
		var event engineEvent
		if err := json.Unmarshal([]byte(test.json), &event); err != nil {
			t.Fatal(err)
		}
		failure := event.failure()
		if failure.Class != test.class || failure.Summary != test.summary {
			t.Fatalf("got %#v, want %s: %s", failure, test.class, test.summary)
		}
	}
}

func TestOperationLogIsScopedAndBounded(t *testing.T) {
	const operation = "/operations/00000000-0000-0000-0000-000000000001"
	index := 0
	upstream := testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1"+operation+"/log" || r.URL.Query().Get("maxrows") != "200" ||
			r.URL.Query().Get("fetchorientation") != "FETCH_NEXT" {
			t.Errorf("unexpected log request: %s", r.URL.RequestURI())
		}
		var rows []string
		for end := min(index+137, 1700); index < end; index++ {
			switch index {
			case 1449:
				rows = append(rows, "ERROR ExecuteStatement: org.apache.kyuubi.KyuubiSQLException: java.lang.IllegalArgumentException: invalid partition secret=fixture-value")
			default:
				rows = append(rows, fmt.Sprintf("INFO stage %04d", index))
			}
		}
		payload, _ := json.Marshal(map[string]any{"logRowSet": rows})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})
	s := &Server{clients: &clients{http: &http.Client{Transport: upstream}, cfg: Config{Kyuubi: "http://kyuubi.test"}}}
	var buffer operationLog
	s.readOperationLog(t.Context(), Profile{KyuubiUser: "fixture"}, operation, &buffer, 50)
	log := buffer.excerpt()
	if index != 1700 || strings.Contains(log, "fixture-value") || !strings.Contains(log, "INFO stage 1448") ||
		!strings.Contains(log, "IllegalArgumentException: invalid partition secret=[REDACTED]") ||
		!strings.HasSuffix(log, "INFO stage 1699") {
		t.Fatalf("unexpected operation log: %s", log)
	}
	failure := failureFromLog(engineEvent{}.failure(), log)
	if failure.Class != "IllegalArgumentException" || failure.Summary != "invalid partition secret=[REDACTED]" {
		t.Fatalf("unexpected failure from log: %#v", failure)
	}
	buffer = operationLog{}
	for i := 0; i < 500; i++ {
		buffer.add(strings.Repeat("汉", 1200))
	}
	buffer.add("ERROR latest failure")
	log = buffer.excerpt()
	if len(log) > maxOperationLog || !utf8.ValidString(log) || !strings.Contains(log, "omitted") || !strings.HasSuffix(log, "ERROR latest failure") {
		t.Fatalf("unexpected log excerpt bounds (bytes=%d)", len(log))
	}
}
