package api

import (
	"fmt"
	"net/http"
	"spark-control-center/backend/internal/domain"
	"time"
)

func parsePage(r *http.Request) (domain.PageFilter, error) {
	v := r.URL.Query()
	f := domain.PageFilter{Page: parsePositive(v.Get("page"), 1), Size: parsePositive(v.Get("pageSize"), 20), Query: v.Get("q"), Operator: v.Get("operator"), Operation: v.Get("operation"), Result: v.Get("result"), Workflow: v.Get("workflow"), Trigger: v.Get("trigger"), ID: v.Get("id")}
	if f.Page > 1000000 || f.Size > 200 {
		return f, fmt.Errorf("invalid pagination")
	}
	for k, p := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		if v.Get(k) != "" {
			t, err := time.Parse(time.RFC3339, v.Get(k))
			if err != nil {
				return f, fmt.Errorf("invalid %s", k)
			}
			*p = &t
		}
	}
	if f.From != nil && f.To != nil && f.To.Before(*f.From) {
		return f, fmt.Errorf("invalid time range")
	}
	return f, nil
}
