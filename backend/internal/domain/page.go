package domain

import "time"

type PageFilter struct {
	Page, Size                                                int
	From, To                                                  *time.Time
	Query, Operator, Operation, Result, Workflow, Trigger, ID string
}
type Page[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}
