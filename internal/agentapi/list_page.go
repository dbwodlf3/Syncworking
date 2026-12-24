package agentapi

import "cmp"

// ListPage selects rows of a list. Open work comes first and is followed by
// the newest finished entries, so the first page shows what matters now.
type ListPage struct {
	Limit  int `json:"limit,omitempty" jsonschema:"Rows to return, from 1 to 500. Defaults to 30. Open entries come first, then the newest."`
	Offset int `json:"offset,omitempty" jsonschema:"Rows to skip when reading older entries. Defaults to 0."`
}

// ListRange tells which part of the list a page shows.
type ListRange struct {
	Offset int `json:"offset"`
	Total  int `json:"total" jsonschema:"All matching entries, including those outside this page."`
}

// Page cuts the selected rows. It returns false for a range outside the limits.
func Page[T any](rows []T, page ListPage) ([]T, ListRange, bool) {
	limit := cmp.Or(page.Limit, 30)
	if limit < 1 || limit > 500 || page.Offset < 0 {
		return nil, ListRange{}, false
	}
	start := min(page.Offset, len(rows))
	return rows[start:min(start+limit, len(rows))], ListRange{Offset: start, Total: len(rows)}, true
}
