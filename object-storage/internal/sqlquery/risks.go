package sqlquery

import (
	"errors"
	"slices"
	"strconv"
)

type statementRisk struct {
	Kind      string `json:"kind"`
	Resource  string `json:"resource"`
	Statement int    `json:"statement,omitempty"`
}

func (risk statementRisk) token() string {
	return strconv.Itoa(max(1, risk.Statement)) + ":" + risk.Kind + ":" + risk.Resource
}

func validRisk(risk statementRisk) bool {
	switch risk.Kind {
	case "overwrite", "update-all", "delete-all":
		_, branch := branchBase(risk.Resource)
		return branch || validTable(risk.Resource)
	case "drop":
		return validNamespace(risk.Resource) || validTable(risk.Resource)
	case "purge", "snapshot-change", "expire", "orphan-clean", "drop-ref", "format-upgrade", "replace-table":
		return validTable(risk.Resource)
	default:
		return false
	}
}

func numberedRisks(risks []statementRisk, ordinal int) []statementRisk {
	numbered := slices.Clone(risks)
	for i := range numbered {
		numbered[i].Statement = ordinal
	}
	return numbered
}

func checkRisks(risks []statementRisk, ordinal int, acknowledged []string) error {
	for _, risk := range numberedRisks(risks, ordinal) {
		if !slices.Contains(acknowledged, risk.token()) {
			return errors.New("SQL risk was not confirmed; submit the run again")
		}
	}
	return nil
}
