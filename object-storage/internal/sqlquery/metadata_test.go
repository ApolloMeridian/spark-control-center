package sqlquery

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSnapshotViewKeepsExactIDsAndAllowedSummary(t *testing.T) {
	const id int64 = 9007199254740993
	parent := id - 1
	out := snapshotView(icebergSnapshot{
		ID: id, Parent: &parent,
		Summary: map[string]string{
			"operation": "append", "total-records": "52", "total-data-files": "private literal",
			"user-note": "private literal",
		},
	}, []string{"main"})
	if out.ID != "9007199254740993" || out.Parent != "9007199254740992" || out.Operation != "append" ||
		out.Summary["total-records"] != "52" {
		t.Fatalf("incorrect snapshot projection: %+v", out)
	}
	raw, err := json.Marshal(out)
	if err != nil || strings.Contains(string(raw), "private literal") {
		t.Fatalf("unfiltered snapshot summary: %s, %v", raw, err)
	}
}
