package sqlquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const maxOperationLog = 32 << 10

var (
	sparkErrorClass   = regexp.MustCompile(`\[([A-Z][A-Z0-9_]{2,70}(?:\.[A-Z0-9_]{1,70})?)\]`)
	exceptionClass    = regexp.MustCompile(`(?:^|[\s:])(?:[\w$]+\.)*([A-Za-z][\w$]*(?:Exception|Error))\s*:`)
	logKeywords       = regexp.MustCompile(`(?i)\b(?:error|warn|exception)\b|caused by:|ExecuteStatement|Exception:`)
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
	if match := sparkErrorClass.FindStringSubmatch(message); len(match) != 0 {
		class = match[1]
	}
	if i := strings.LastIndex(message, "Caused by: "); i >= 0 {
		message = message[i+len("Caused by: "):]
	}
	message, _, _ = strings.Cut(strings.TrimSpace(message), "\n")
	if match := exceptionClass.FindStringSubmatch(message); len(match) != 0 {
		if class == "" {
			class = match[1]
		}
		_, message, _ = strings.Cut(message, match[0])
	}
	if match := sparkErrorClass.FindStringSubmatch(message); len(match) != 0 {
		message = strings.Replace(message, match[0], "", 1)
	}
	return class, limitText(strings.TrimSpace(redactDiagnostic(message)), 1024)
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

func excerptLog(lines []string) string {
	for i, line := range lines {
		lines[i] = limitText(redactDiagnostic(line), 4096)
	}
	if combined := strings.Join(lines, "\n"); len(lines) <= 200 && len(combined) <= maxOperationLog {
		return combined
	}
	keep := make([]bool, len(lines))
	for i, line := range lines {
		if i >= len(lines)-60 {
			keep[i] = true
		} else if logKeywords.MatchString(line) {
			for j := max(0, i-3); j < min(len(lines), i+4); j++ {
				keep[j] = true
			}
		}
	}
	// Fill the byte budget from newest to oldest so the final failure stays visible.
	var selected []string
	used, omitted := 0, 0
	for i := len(lines) - 1; i >= 0; i-- {
		if keep[i] && used+len(lines[i])+1 <= maxOperationLog-128 {
			if omitted != 0 {
				selected = append(selected, fmt.Sprintf("… [%d lines omitted] …", omitted))
				used += len(selected[len(selected)-1]) + 1
				omitted = 0
			}
			selected = append(selected, lines[i])
			used += len(lines[i]) + 1
		} else {
			omitted++
		}
	}
	if omitted != 0 {
		selected = append(selected, fmt.Sprintf("… [%d lines omitted] …", omitted))
	}
	var output strings.Builder
	for i := len(selected) - 1; i >= 0; i-- {
		output.WriteString(selected[i])
		if i > 0 {
			output.WriteByte('\n')
		}
	}
	return output.String()
}

func (s *Server) operationLog(p Profile, operationPath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var lines []string
	for i := 0; i < 5; i++ {
		var result struct {
			Rows []string `json:"logRowSet"`
		}
		if _, err := s.clients.engine(ctx, p, http.MethodGet, operationPath+"/log?maxrows=200&fetchorientation=FETCH_NEXT", nil, &result); err != nil {
			break
		}
		for _, row := range result.Rows[:min(200, len(result.Rows))] {
			lines = append(lines, strings.SplitN(limitText(row, 8192), "\n", 30)...)
			if len(lines) >= 1000 {
				return excerptLog(lines)
			}
		}
		if len(result.Rows) < 200 {
			break
		}
	}
	return excerptLog(lines)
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
