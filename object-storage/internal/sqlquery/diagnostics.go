package sqlquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxOperationLog = 32 << 10
	logPageSize     = 200
	logTailLines    = 120
	logContextLines = 160
)

var (
	sparkErrorClass   = regexp.MustCompile(`\[([A-Z][A-Z0-9_]{2,70}(?:\.[A-Z0-9_]{1,70})?)\]`)
	exceptionClass    = regexp.MustCompile(`(?:^|[\s:])(?:[\w$]+\.)*([A-Za-z][\w$]*(?:Exception|Error))\s*:`)
	logKeywords       = regexp.MustCompile(`(?i)\b(?:error|warn|exception)\b|caused by:|ExecuteStatement|Exception:`)
	logErrorPrefix    = regexp.MustCompile(`(?i)(?:^|\s)\[?ERROR\]?\s+(?:[\w.$-]+\s*:\s*)?`)
	diagnosticSecrets = []*regexp.Regexp{
		regexp.MustCompile(`(?i)((?:proxy-)?authorization["']?\s*[:=]\s*["']?(?:bearer|basic)\s+)\S+`),
		regexp.MustCompile(`(?i)((?:password|passwd|secret|token|credential|access[-_.]?key|private[-_.]?key|signature|x-amz-security-token)[\w.-]*["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&}]+)`),
		regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/@]+:[^\s/@]+@`),
	}
)

type engineEvent struct {
	State     string          `json:"state"`
	User      string          `json:"sessionUser"`
	Exception json.RawMessage `json:"exception"`
	Message   json.RawMessage `json:"message"`
	Error     json.RawMessage `json:"error"`
}

type engineFailure struct {
	Class   string
	Summary string
}

func (e engineFailure) Error() string {
	if e.Class == "" {
		return e.Summary
	}
	return "[" + e.Class + "] " + e.Summary
}

func (e engineEvent) failure() engineFailure {
	for _, raw := range []json.RawMessage{e.Exception, e.Message, e.Error} {
		class, summary := exceptionDetails(raw, 0)
		if summary != "" {
			return engineFailure{class, summary}
		}
	}
	switch strings.TrimSuffix(e.State, "_STATE") {
	case "CANCELED", "CANCELLED":
		return engineFailure{"", "Spark operation was cancelled"}
	case "TIMEDOUT", "TIMEOUT":
		return engineFailure{"", "Spark operation timed out"}
	default:
		return engineFailure{"", "Spark execution failed"}
	}
}

func exceptionDetails(raw json.RawMessage, depth int) (string, string) {
	if len(raw) == 0 || depth >= 12 {
		return "", ""
	}
	var message string
	if json.Unmarshal(raw, &message) == nil {
		return exceptionMessage(message)
	}
	var detail struct {
		Message          string          `json:"message"`
		LocalizedMessage string          `json:"localizedMessage"`
		Cause            json.RawMessage `json:"cause"`
	}
	if json.Unmarshal(raw, &detail) != nil {
		return "", ""
	}
	message = detail.Message
	if message == "" {
		message = detail.LocalizedMessage
	}
	class, summary := exceptionMessage(message)
	causeClass, cause := exceptionDetails(detail.Cause, depth+1)
	if cause != "" {
		summary = cause
		if causeClass != "" && (class == "" || strings.HasSuffix(class, "Exception") || strings.ToUpper(causeClass) == causeClass) {
			class = causeClass
		}
	}
	return class, summary
}

func exceptionMessage(message string) (string, string) {
	class := ""
	if i := strings.LastIndex(message, "Caused by: "); i >= 0 {
		message = message[i+len("Caused by: "):]
	}
	message, _, _ = strings.Cut(strings.TrimSpace(message), "\n")
	if matches := exceptionClass.FindAllStringSubmatchIndex(message, -1); len(matches) != 0 {
		last := matches[len(matches)-1]
		class, message = message[last[2]:last[3]], message[last[1]:]
	}
	for _, match := range sparkErrorClass.FindAllStringSubmatch(message, -1) {
		switch match[1] {
		case "TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL", "REDACTED":
			continue
		}
		class, message = match[1], strings.Replace(message, match[0], "", 1)
		break
	}
	return class, limitText(strings.TrimSpace(redactDiagnostic(message)), 1024)
}

func failureFromLog(failure engineFailure, log string) engineFailure {
	if failure.Class != "" || failure.Summary != "Spark execution failed" {
		return failure
	}
	lines := strings.Split(log, "\n")
	var fallback string
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if prefix := logErrorPrefix.FindStringIndex(line); prefix != nil {
			line = line[prefix[1]:]
			if fallback == "" && strings.TrimSpace(line) != "" {
				fallback = limitText(strings.TrimSpace(line), 1024)
			}
		} else if !exceptionClass.MatchString(line) {
			continue
		}
		class, summary := exceptionMessage(line)
		if class != "" && summary != "" {
			return engineFailure{class, summary}
		}
	}
	if fallback != "" {
		failure.Summary = fallback
	}
	return failure
}

func redactDiagnostic(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", "")
	for _, pattern := range diagnosticSecrets {
		text = pattern.ReplaceAllString(text, "${1}[REDACTED]")
	}
	return text
}

func limitText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	end := maxBytes - len("…")
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}

type logLine struct {
	number int
	text   string
}

type operationLog struct {
	tail                                                 [logTailLines]logLine
	important                                            [logContextLines]logLine
	count, importantCount, lastImportant, contextThrough int
}

func (log *operationLog) add(text string) {
	text = limitText(redactDiagnostic(text), 4096)
	log.count++
	line := logLine{log.count, text}
	log.tail[(log.count-1)%len(log.tail)] = line
	first := log.count
	if logKeywords.MatchString(text) {
		first = max(1, log.count-3)
		log.contextThrough = log.count + 3
	}
	if log.count <= log.contextThrough {
		for n := max(first, log.lastImportant+1); n <= log.count; n++ {
			log.important[log.importantCount%len(log.important)] = log.tail[(n-1)%len(log.tail)]
			log.importantCount++
		}
		log.lastImportant = log.count
	}
}

func (log *operationLog) excerpt() string {
	selected := make([]logLine, 0, len(log.tail)+len(log.important))
	earliestTail := max(1, log.count-len(log.tail)+1)
	// Keep the newest lines and leave space for older errors even when the tail is noisy.
	budget := maxOperationLog - 128
	tailBudget := budget * 2 / 3
	n := log.count
	for ; n >= earliestTail; n-- {
		line := log.tail[(n-1)%len(log.tail)]
		if len(line.text)+64 > tailBudget {
			break
		}
		selected = append(selected, line)
		tailBudget -= len(line.text) + 64
		budget -= len(line.text) + 64
	}
	for i := log.importantCount - 1; i >= max(0, log.importantCount-len(log.important)); i-- {
		line := log.important[i%len(log.important)]
		if line.number > n || len(line.text)+64 > budget {
			continue
		}
		selected = append(selected, line)
		budget -= len(line.text) + 64
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].number < selected[j].number })
	var output strings.Builder
	last := 0
	for _, line := range selected {
		if line.number > last+1 {
			fmt.Fprintf(&output, "… [%d lines omitted] …\n", line.number-last-1)
		}
		output.WriteString(line.text)
		output.WriteByte('\n')
		last = line.number
	}
	return strings.TrimSuffix(output.String(), "\n")
}

func (s *Server) readOperationLog(ctx context.Context, p Profile, operationPath string, log *operationLog, pages int) {
	for i := 0; i < pages; i++ {
		var result struct {
			Rows []string `json:"logRowSet"`
		}
		if _, err := s.clients.engine(ctx, p, http.MethodGet, operationPath+"/log?maxrows=200&fetchorientation=FETCH_NEXT", nil, &result); err != nil {
			break
		}
		for _, row := range result.Rows[:min(logPageSize, len(result.Rows))] {
			// Operation log entries can contain multiline stack traces.
			if len(row) > 8192 {
				row = limitText(row, 4096) + "\n…\n" + row[len(row)-4096:]
			}
			for _, line := range strings.Split(row, "\n") {
				log.add(line)
			}
		}
		if len(result.Rows) == 0 {
			break
		}
	}
}

func (s *Server) sampleOperationLog(ctx context.Context, p Profile, operationPath, id string, log *operationLog) {
	check, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	var requested bool
	err := s.db.QueryRow(check, `SELECT COALESCE(log_requested_until>now(),false)
		FROM console_sql_queries WHERE id=$1 AND state='running'`, id).Scan(&requested)
	if err != nil || !requested {
		return
	}
	before := log.count
	s.readOperationLog(check, p, operationPath, log, 5)
	if log.count != before {
		_, _ = s.db.Exec(ctx, `UPDATE console_sql_queries SET driver_log=$2
			WHERE id=$1 AND state='running'`, id, log.excerpt())
	}
}

func diagnose(q *query, err error) {
	if err == nil {
		return
	}
	var failure engineFailure
	if errors.As(err, &failure) {
		q.ErrorClass, q.ErrorSummary = failure.Class, failure.Summary
	} else {
		q.ErrorSummary = limitText(redactDiagnostic(err.Error()), 1024)
	}
}
