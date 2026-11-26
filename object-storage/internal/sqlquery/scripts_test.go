package sqlquery

import (
	"slices"
	"testing"
	"time"
)

func TestSplitSparkScript(t *testing.T) {
	sql := "USE polaris.somewhere; SELECT 'one;two', `a;b`; /* outer /* ; */ */ -- ;\nSELECT 3; -- done"
	want := []string{"USE polaris.somewhere", "SELECT 'one;two', `a;b`", "/* outer /* ; */ */ -- ;\nSELECT 3"}
	if got, err := splitStatements(sql); err != nil || !slices.Equal(got, want) {
		t.Fatalf("splitStatements = %q, %v", got, err)
	}
	for _, source := range []string{"SELECT 'unclosed", "/* unclosed", "-- empty"} {
		if _, err := splitStatements(source); err == nil {
			t.Fatalf("invalid script accepted: %q", source)
		}
	}
}

func TestPlanningPositionInScript(t *testing.T) {
	const source = "SELECT 1;\r\n  SELECT '🙂' BOGUS\r\nFROMM table_name"
	parts, err := splitSQL(source)
	if err != nil || len(parts) != 2 {
		t.Fatalf("splitSQL = %v, %v", parts, err)
	}
	if line, column := planningPosition(source, parts[1], 1, 12); line != 2 || column != 15 {
		t.Errorf("first line = %d:%d, want 2:15", line, column)
	}
	if line, column := planningPosition(source, parts[1], 2, 1); line != 3 || column != 1 {
		t.Errorf("second line = %d:%d, want 3:1", line, column)
	}
}

func TestRiskConfirmationMatchesStatementAndTarget(t *testing.T) {
	risks := []statementRisk{{Kind: "purge", Resource: "polaris.qa.items"}}
	for _, token := range []string{"1:purge:polaris.qa.items", "2:drop:polaris.qa.items", "2:purge:polaris.qa.other"} {
		if checkRisks(risks, 2, []string{token}) == nil {
			t.Errorf("accepted unrelated confirmation %q", token)
		}
	}
	if err := checkRisks(risks, 2, []string{"2:purge:polaris.qa.items"}); err != nil {
		t.Fatal(err)
	}
}

func TestSQLRetentionDuration(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"30s": 30 * time.Second, "10m": 10 * time.Minute, "4h": 4 * time.Hour, "1d": 24 * time.Hour,
	} {
		if got, err := retentionDuration(value); err != nil || got != want {
			t.Errorf("retentionDuration(%s) = %v, %v", value, got, err)
		}
	}
	for _, value := range []string{"9999999999999d", "-1d", "one day"} {
		if _, err := retentionDuration(value); err == nil {
			t.Errorf("invalid duration accepted: %s", value)
		}
	}
}
