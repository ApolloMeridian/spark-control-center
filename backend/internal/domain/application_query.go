package domain

import "time"

type ApplicationQuery struct {
	Scope                                                     string
	From, To                                                  time.Time
	Namespaces                                                []string
	Keyword, State, Owner, Namespace, Sort, Direction, UserID string
	Favorite                                                  bool
	Page, PageSize                                            int
}
