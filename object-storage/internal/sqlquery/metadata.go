package sqlquery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"
)

type icebergMetadata struct {
	TableInfo
	FormatVersion int               `json:"format-version"`
	Properties    map[string]string `json:"properties"`
	SortOrderID   int               `json:"default-sort-order-id"`
	SortOrders    []struct {
		ID     int `json:"order-id"`
		Fields []struct {
			Transform string `json:"transform"`
			SourceID  int    `json:"source-id"`
			Direction string `json:"direction"`
			NullOrder string `json:"null-order"`
		} `json:"fields"`
	} `json:"sort-orders"`
	Snapshots []icebergSnapshot `json:"snapshots"`
	Refs      map[string]struct {
		ID int64 `json:"snapshot-id"`
	} `json:"refs"`
	Statistics          []struct{} `json:"statistics"`
	PartitionStatistics []struct{} `json:"partition-statistics"`
	MetadataLog         []struct {
		Timestamp int64 `json:"timestamp-ms"`
	} `json:"metadata-log"`
}

type icebergSnapshot struct {
	ID        int64             `json:"snapshot-id"`
	Parent    *int64            `json:"parent-snapshot-id"`
	Timestamp int64             `json:"timestamp-ms"`
	SchemaID  *int              `json:"schema-id"`
	Summary   map[string]string `json:"summary"`
}

type snapshotSummary struct {
	ID        string            `json:"snapshot-id"`
	Parent    string            `json:"parent-snapshot-id,omitempty"`
	Timestamp int64             `json:"timestamp-ms"`
	SchemaID  *int              `json:"schema-id,omitempty"`
	Operation string            `json:"operation,omitempty"`
	Summary   map[string]string `json:"summary"`
	Refs      []string          `json:"refs"`
}

var credentialProperty = regexp.MustCompile(`(?i)secret|password|passwd|token|credential|access[-_.]?key|private[-_.]?key`)

func snapshotView(item icebergSnapshot, refs []string) snapshotSummary {
	out := snapshotSummary{ID: strconv.FormatInt(item.ID, 10), Timestamp: item.Timestamp, SchemaID: item.SchemaID, Summary: map[string]string{}, Refs: refs}
	if item.Parent != nil {
		out.Parent = strconv.FormatInt(*item.Parent, 10)
	}
	switch op := item.Summary["operation"]; op {
	case "append", "replace", "overwrite", "delete":
		out.Operation = op
	}
	for _, key := range []string{"added-data-files", "deleted-data-files", "added-records", "deleted-records", "added-files-size", "removed-files-size", "added-delete-files", "removed-delete-files", "total-records", "total-data-files", "total-delete-files", "total-files-size", "total-position-deletes", "total-equality-deletes", "changed-partition-count", "source-snapshot-id"} {
		if n, err := strconv.ParseInt(item.Summary[key], 10, 64); err == nil && n >= 0 {
			out.Summary[key] = strconv.FormatInt(n, 10)
		}
	}
	return out
}

func (metadata icebergMetadata) referenceNames() map[int64][]string {
	names := make(map[int64][]string)
	for name, ref := range metadata.Refs {
		names[ref.ID] = append(names[ref.ID], name)
	}
	for _, aliases := range names {
		slices.Sort(aliases)
	}
	return names
}

func (s *Server) tableMetadata(w http.ResponseWriter, r *http.Request, x user, mode string) (icebergMetadata, bool) {
	var result struct {
		Metadata icebergMetadata `json:"metadata"`
	}
	name := r.URL.Query().Get("name")
	if !validTable(name) || !s.cfg.ownsResource(name) {
		reply(w, 400, nil, "invalid table")
		return result.Metadata, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	permissions, err := s.grantsFor(ctx, x, false)
	g, allowed := permits(permissions, "table", name, "metadataRead")
	if err != nil || !allowed {
		reply(w, 404, nil, "table unavailable")
		return result.Metadata, false
	}
	select {
	case s.metadataSlots <- struct{}{}:
		defer func() { <-s.metadataSlots }()
	default:
		reply(w, 429, nil, "table metadata is busy; retry shortly")
		return result.Metadata, false
	}
	session, err := s.clients.catalog(ctx)
	if err != nil {
		reply(w, 503, nil, "Polaris catalog unavailable")
		return result.Metadata, false
	}
	path := session.tablePath(name)
	err = session.callBounded(ctx, http.MethodGet, path+"?snapshots="+mode, nil, &result, s.cfg.MetadataBytes)
	var status catalogFailure
	if errors.As(err, &status) && (status == http.StatusBadRequest || status == http.StatusNotImplemented) {
		result.Metadata = icebergMetadata{}
		err = session.callBounded(ctx, http.MethodGet, path, nil, &result, s.cfg.MetadataBytes)
	}
	metadata := result.Metadata
	if isCatalogNotFound(err) || (err == nil && (!uuidPattern.MatchString(metadata.UUID) || (g.UUID != "" && g.UUID != metadata.UUID))) {
		reply(w, 404, nil, "table unavailable or replaced")
		return metadata, false
	}
	if err != nil {
		reply(w, 503, nil, "Polaris table metadata unavailable or exceeds its byte limit")
		return metadata, false
	}
	metadata.Comment = metadata.Properties["comment"]
	return metadata, true
}

func (s *Server) table(w http.ResponseWriter, r *http.Request, x user) {
	metadata, ok := s.tableMetadata(w, r, x, "refs")
	if !ok {
		return
	}
	var current *snapshotSummary
	if metadata.CurrentSnapshotID != nil {
		for _, item := range metadata.Snapshots {
			if item.ID == *metadata.CurrentSnapshotID {
				summary := snapshotView(item, metadata.referenceNames()[item.ID])
				current = &summary
				break
			}
		}
	}
	for key := range metadata.Properties {
		if credentialProperty.MatchString(key) {
			metadata.Properties[key] = "***"
		}
	}
	replyTableMetadata(w, struct {
		TableInfo
		FormatVersion       int               `json:"format-version"`
		Properties          map[string]string `json:"properties"`
		Current             *snapshotSummary  `json:"current-snapshot"`
		Statistics          int               `json:"statistics-file-count"`
		PartitionStatistics int               `json:"partition-statistics-file-count"`
	}{metadata.TableInfo, metadata.FormatVersion, metadata.Properties, current, len(metadata.Statistics), len(metadata.PartitionStatistics)})
}

func (s *Server) tableSnapshots(w http.ResponseWriter, r *http.Request, x user) {
	const perPage = 50
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > 100000 {
			reply(w, 400, nil, "invalid snapshot page")
			return
		}
	}
	metadata, ok := s.tableMetadata(w, r, x, "all")
	if !ok {
		return
	}
	slices.SortFunc(metadata.Snapshots, func(a, b icebergSnapshot) int {
		if order := cmp.Compare(b.Timestamp, a.Timestamp); order != 0 {
			return order
		}
		return cmp.Compare(b.ID, a.ID)
	})
	start := min((page-1)*perPage, len(metadata.Snapshots))
	end := min(start+perPage, len(metadata.Snapshots))
	refs := metadata.referenceNames()
	items := make([]snapshotSummary, 0, end-start)
	for _, item := range metadata.Snapshots[start:end] {
		items = append(items, snapshotView(item, refs[item.ID]))
	}
	replyTableMetadata(w, map[string]any{"snapshots": items, "hasNext": end < len(metadata.Snapshots)})
}

func (s *Server) tableEvolution(w http.ResponseWriter, r *http.Request, x user) {
	metadata, ok := s.tableMetadata(w, r, x, "refs")
	if !ok {
		return
	}
	log := metadata.MetadataLog[max(0, len(metadata.MetadataLog)-100):]
	replyTableMetadata(w, map[string]any{
		"schemas": metadata.Schemas, "current-schema-id": metadata.CurrentSchemaID,
		"partition-specs": metadata.PartitionSpecs, "default-spec-id": metadata.DefaultSpecID,
		"sort-orders": metadata.SortOrders, "default-sort-order-id": metadata.SortOrderID,
		"metadata-log": log,
	})
}

func replyTableMetadata(w http.ResponseWriter, metadata any) {
	raw, err := json.Marshal(metadata)
	if err != nil || len(raw) > 512<<10 {
		reply(w, 503, nil, "table metadata exceeds its response size limit")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}
