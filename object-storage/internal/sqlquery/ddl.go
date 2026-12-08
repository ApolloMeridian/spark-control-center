package sqlquery

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func (s *Server) tableDDL(w http.ResponseWriter, r *http.Request, x user) {
	metadata, ok := s.tableMetadata(w, r, x, "refs")
	if !ok {
		return
	}
	ddl, err := icebergDDL(r.URL.Query().Get("name"), metadata)
	if err != nil {
		reply(w, 422, nil, err.Error())
		return
	}
	replyTableMetadata(w, map[string]string{"sql": ddl})
}

func ddlIdentifier(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }

func ddlString(value string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'", "\r", "\\r", "\n", "\\n", "\t", "\\t", "\x00", "").Replace(value) + "'"
}

var decimalType = regexp.MustCompile(`^decimal\(([0-9]{1,2}),\s*([0-9]{1,2})\)$`)

func icebergSQLType(raw json.RawMessage, depth int) (string, error) {
	unsupported := errors.New("table contains an Iceberg type that Spark 3.5 cannot render as DDL")
	if depth > 24 {
		return "", unsupported
	}
	var primitive string
	if json.Unmarshal(raw, &primitive) == nil {
		types := map[string]string{
			"boolean": "BOOLEAN", "int": "INT", "long": "BIGINT", "float": "FLOAT", "double": "DOUBLE",
			"date": "DATE", "timestamp": "TIMESTAMP_NTZ", "timestamptz": "TIMESTAMP_LTZ", "string": "STRING", "binary": "BINARY",
		}
		if mapped := types[primitive]; mapped != "" {
			return mapped, nil
		}
		if match := decimalType.FindStringSubmatch(primitive); len(match) == 3 {
			precision, _ := strconv.Atoi(match[1])
			scale, _ := strconv.Atoi(match[2])
			if precision <= 38 && precision > 0 && scale <= precision {
				return fmt.Sprintf("DECIMAL(%d,%d)", precision, scale), nil
			}
		}
		return "", unsupported
	}
	var complex struct {
		Type    string          `json:"type"`
		Element json.RawMessage `json:"element"`
		Key     json.RawMessage `json:"key"`
		Value   json.RawMessage `json:"value"`
		Fields  []struct {
			Name string          `json:"name"`
			Type json.RawMessage `json:"type"`
		} `json:"fields"`
	}
	if json.Unmarshal(raw, &complex) != nil {
		return "", unsupported
	}
	switch complex.Type {
	case "struct":
		fields := make([]string, 0, len(complex.Fields))
		for _, field := range complex.Fields {
			dataType, err := icebergSQLType(field.Type, depth+1)
			if err != nil {
				return "", err
			}
			fields = append(fields, ddlIdentifier(field.Name)+": "+dataType)
		}
		return "STRUCT<" + strings.Join(fields, ", ") + ">", nil
	case "list":
		element, err := icebergSQLType(complex.Element, depth+1)
		return "ARRAY<" + element + ">", err
	case "map":
		key, err := icebergSQLType(complex.Key, depth+1)
		if err != nil {
			return "", err
		}
		value, err := icebergSQLType(complex.Value, depth+1)
		return "MAP<" + key + ", " + value + ">", err
	default:
		return "", unsupported
	}
}

var sizedTransform = regexp.MustCompile(`^(bucket|truncate)\[([1-9][0-9]{0,8})\]$`)

func ddlTransform(transform, column string) (string, error) {
	if column != "" {
		switch transform {
		case "identity":
			return column, nil
		case "year", "month", "day", "hour":
			return transform + "s(" + column + ")", nil
		default:
			if match := sizedTransform.FindStringSubmatch(transform); len(match) == 3 {
				return match[1] + "(" + match[2] + ", " + column + ")", nil
			}
		}
	}
	return "", errors.New("unsupported Iceberg partition or sort transform")
}

func editableDDLProperty(key string) bool {
	if credentialProperty.MatchString(key) || strings.HasSuffix(key, ".impl") || strings.HasSuffix(key, ".path") || strings.HasSuffix(key, ".location") {
		return false
	}
	if slices.Contains([]string{"write.format.default", "write.distribution-mode", "write.target-file-size-bytes", "write.wap.enabled",
		"write.object-storage.enabled", "gc.enabled"}, key) {
		return true
	}
	for _, prefix := range []string{"write.parquet.", "write.orc.", "write.avro.", "write.delete.", "write.update.", "write.merge.",
		"write.metadata.", "write.spark.", "read.", "commit.", "history.expire.", "compatibility.", "metrics."} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func icebergDDL(name string, metadata icebergMetadata) (string, error) {
	if !validTable(name) {
		return "", errors.New("invalid Iceberg table")
	}
	var columns []string
	sources := map[int]string{}
	for _, schema := range metadata.Schemas {
		if schema.ID != metadata.CurrentSchemaID {
			continue
		}
		for _, field := range schema.Fields {
			dataType, err := icebergSQLType(field.Type, 0)
			if err != nil {
				return "", err
			}
			sources[field.ID] = ddlIdentifier(field.Name)
			column := sources[field.ID] + " " + dataType
			if field.Required {
				column += " NOT NULL"
			}
			if field.Doc != "" {
				column += " COMMENT " + ddlString(field.Doc)
			}
			columns = append(columns, column)
		}
	}
	if len(columns) == 0 {
		return "", errors.New("Iceberg table current schema unavailable")
	}
	parts := strings.Split(name, ".")
	for i, part := range parts {
		parts[i] = ddlIdentifier(part)
	}
	resource := strings.Join(parts, ".")
	ddl := "CREATE TABLE " + resource + " (\n  " + strings.Join(columns, ",\n  ") + "\n) USING iceberg"
	if metadata.Comment != "" {
		ddl += "\nCOMMENT " + ddlString(metadata.Comment)
	}
	for _, spec := range metadata.PartitionSpecs {
		if spec.ID != metadata.DefaultSpecID || len(spec.Fields) == 0 {
			continue
		}
		transforms := []string{}
		for _, field := range spec.Fields {
			if field.Transform == "void" {
				continue
			}
			transform, err := ddlTransform(field.Transform, sources[field.SourceID])
			if err != nil {
				return "", err
			}
			transforms = append(transforms, transform)
		}
		if len(transforms) > 0 {
			ddl += "\nPARTITIONED BY (" + strings.Join(transforms, ", ") + ")"
		}
	}
	var properties []string
	for key, value := range metadata.Properties {
		if editableDDLProperty(key) {
			properties = append(properties, ddlString(key)+" = "+ddlString(value))
		}
	}
	if metadata.FormatVersion >= 1 && metadata.FormatVersion <= 3 {
		properties = append(properties, "'format-version' = '"+strconv.Itoa(metadata.FormatVersion)+"'")
	}
	slices.Sort(properties)
	if len(properties) != 0 {
		ddl += "\nTBLPROPERTIES (\n  " + strings.Join(properties, ",\n  ") + "\n)"
	}
	ddl += ";"
	for _, order := range metadata.SortOrders {
		if order.ID != metadata.SortOrderID || len(order.Fields) == 0 {
			continue
		}
		fields := make([]string, 0, len(order.Fields))
		for _, field := range order.Fields {
			transform, err := ddlTransform(field.Transform, sources[field.SourceID])
			if err != nil || !slices.Contains([]string{"asc", "desc"}, field.Direction) ||
				!slices.Contains([]string{"nulls-first", "nulls-last"}, field.NullOrder) {
				return "", errors.New("unsupported Iceberg sort order")
			}
			fields = append(fields, transform+" "+strings.ToUpper(field.Direction+" "+strings.ReplaceAll(field.NullOrder, "-", " ")))
		}
		ddl += "\n\nALTER TABLE " + resource + " WRITE ORDERED BY " + strings.Join(fields, ", ") + ";"
	}
	return ddl, nil
}
