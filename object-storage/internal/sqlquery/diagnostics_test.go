package sqlquery

import (
	"encoding/json"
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
	upstream := testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1"+operation+"/log" || r.URL.Query().Get("maxrows") != "200" {
			t.Errorf("unexpected log request: %s", r.URL.RequestURI())
		}
		log := `{"logRowSet":["WARN AWS_SECRET_ACCESS_KEY=fixture-value","ERROR failure details"]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(log))}, nil
	})
	s := &Server{clients: &clients{http: &http.Client{Transport: upstream}, cfg: Config{Kyuubi: "http://kyuubi.test"}}}
	log := s.operationLog(Profile{KyuubiUser: "fixture"}, operation)
	if strings.Contains(log, "fixture-value") || !strings.Contains(log, "ERROR failure details") {
		t.Fatalf("unexpected operation log: %s", log)
	}
	lines := make([]string, 500)
	for i := range lines {
		lines[i] = strings.Repeat("汉", 1200)
	}
	lines[len(lines)-1] = "ERROR latest failure"
	log = excerptLog(lines)
	if len(log) > maxOperationLog || !utf8.ValidString(log) || !strings.Contains(log, "omitted") || !strings.HasSuffix(log, "ERROR latest failure") {
		t.Fatalf("unexpected log excerpt bounds (bytes=%d)", len(log))
	}
}
