package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

var previewSlot = make(chan struct{}, 1)

type previewSearch struct {
	Version string   `json:"version"`
	Keys    []string `json:"keys"`
	Column  *int     `json:"column,omitempty"`
	Exact   bool     `json:"exact"`
}

// A broken decoder pipe also leaves unread bytes. Only the source reader can
// tell us whether the provider ended the stream before the advertised size.
type previewInput struct {
	io.LimitedReader
	sourceErr error
}

func (p *previewInput) Read(buf []byte) (int, error) {
	n, err := p.LimitedReader.Read(buf)
	if err != nil && (err != io.EOF || p.N > 0) {
		p.sourceErr = err
	}
	return n, err
}

// Only stable codes and numeric measurements may cross the decoder boundary.
// Exception text may include cell data, search terms or schema details.
func previewErrorCode(ctx context.Context, exit int, cpu time.Duration, body *previewInput) string {
	if ctx.Err() == context.DeadlineExceeded {
		return "preview_timeout"
	}
	if body.sourceErr != nil {
		if body.sourceErr == io.EOF || body.sourceErr == io.ErrUnexpectedEOF {
			return "preview_incomplete"
		}
		return "preview_read_failed"
	}
	if exit < 0 && cpu >= 5900*time.Millisecond {
		return "preview_cpu_limit"
	}
	switch exit {
	case 20:
		return "preview_memory_limit"
	case 21:
		return "preview_unsupported"
	case 22:
		return "preview_invalid_file"
	case 23:
		return "preview_incomplete"
	case 26:
		return "preview_cpu_limit"
	case 24, 25:
		return "preview_decoder_unavailable"
	}
	if body.N > 0 {
		return "preview_decoder_unavailable"
	}
	return "preview_decode_failed"
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	c, b, k := target(r)
	p, e := s.authorize(r, c, b, k, "read")
	if e != nil {
		s.respond(w, nil, e)
		return
	}
	fmt := strings.TrimPrefix(strings.ToLower(path.Ext(k)), ".")
	if fmt != "avro" && fmt != "parquet" && fmt != "orc" {
		s.respond(w, nil, fail(415, "unsupported_format"))
		return
	}
	var search previewSearch
	if r.Method == http.MethodPost {
		if decode(w, r, &search, 24576) != nil || search.Version == "" || len(search.Keys) < 1 || len(search.Keys) > 20 ||
			(search.Column != nil && (*search.Column < 0 || *search.Column >= 64)) {
			s.respond(w, nil, fail(400, "invalid_request"))
			return
		}
		seen := make(map[string]bool, len(search.Keys))
		for _, key := range search.Keys {
			if strings.TrimSpace(key) == "" || utf8.RuneCountInString(key) > 256 || seen[key] {
				s.respond(w, nil, fail(400, "invalid_request"))
				return
			}
			seen[key] = true
		}
	}
	release, ok := s.transfer(w, r)
	if !ok {
		return
	}
	defer release()
	select {
	case previewSlot <- struct{}{}:
		defer func() { <-previewSlot }()
	default:
		s.respond(w, nil, fail(429, "preview_busy"))
		return
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	head, e := p.Head(ctx, b, k)
	if e != nil {
		s.respond(w, nil, e)
		return
	}
	if search.Version != "" && search.Version != head.Version {
		s.respond(w, nil, fail(409, "version_conflict"))
		return
	}
	const limit = 16 << 20
	if head.Size <= 0 || head.Size > limit {
		s.respond(w, nil, fail(413, "preview_size_limit"))
		return
	}
	stream, e := p.Open(ctx, b, k, head.Version)
	if e != nil {
		s.respond(w, nil, e)
		return
	}
	defer stream.Close()
	body := &previewInput{LimitedReader: io.LimitedReader{R: stream, N: head.Size}}
	var input io.Reader = body
	searching := len(search.Keys) > 0
	// Keep search keys out of URLs, process arguments, and logs.
	if searching {
		search.Version = ""
		header, _ := json.Marshal(search)
		input = io.MultiReader(bytes.NewReader(append(header, '\n')), body)
	}
	outcome := s.decodePreview(ctx, input, fmt, head.Size, searching)
	raw := outcome.raw
	e = outcome.err
	var result map[string]json.RawMessage
	if outcome.exit != 0 || e != nil || body.sourceErr != nil || body.N != 0 || len(raw) > 1<<20 || json.Unmarshal(raw, &result) != nil || result == nil {
		if r.Context().Err() != nil {
			return
		}
		code := previewErrorCode(ctx, outcome.exit, outcome.cpu, body)
		if (outcome.stage == "connect" || outcome.stage == "start") && ctx.Err() == nil {
			code = "preview_decoder_unavailable"
		}
		var errno syscall.Errno
		errors.As(e, &errno)
		s.Logger.Warn("object preview failed", "code", code, "format", fmt, "search", len(search.Keys) > 0,
			"size_bytes", head.Size, "source_bytes_read", head.Size-body.N, "decode_budget_mib", s.Config.PreviewDecodeMemoryMiB,
			"stage", outcome.stage, "errno", int(errno), "signal", outcome.signal,
			"exit_code", outcome.exit, "cpu_ms", outcome.cpu.Milliseconds(), "elapsed_ms", time.Since(started).Milliseconds())
		s.respond(w, nil, fail(422, code))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	result["version"], _ = json.Marshal(head.Version)
	s.respond(w, result, nil)
}

type decodeOutcome struct {
	raw    []byte
	err    error
	stage  string
	signal string
	exit   int
	cpu    time.Duration
}

func (s *Server) decodePreview(ctx context.Context, input io.Reader, format string, size int64, searching bool) (out decodeOutcome) {
	out.exit = -1
	if os.Getenv("STORAGE_PREVIEW_MODE") == "socket" {
		out.stage = "connect"
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", "/run/scc-preview/decoder.sock")
		if err != nil {
			out.err = err
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		if deadline, ok := ctx.Deadline(); ok {
			if out.err = conn.SetDeadline(deadline); out.err != nil {
				return
			}
		}
		out.stage = "send"
		flag := "0"
		if searching {
			flag = "1"
		}
		if _, out.err = io.WriteString(conn, format+" "+strconv.FormatInt(size, 10)+" "+flag+"\n"); out.err != nil {
			return
		}
		if _, out.err = io.Copy(conn, input); out.err != nil {
			return
		}
		if out.err = conn.(*net.UnixConn).CloseWrite(); out.err != nil {
			return
		}
		out.stage = "receive"
		var status [5]byte
		if _, out.err = io.ReadFull(conn, status[:]); out.err != nil {
			return
		}
		out.exit = int(status[0])
		out.cpu = time.Duration(binary.BigEndian.Uint32(status[1:])) * time.Millisecond
		out.stage = "decode"
		out.raw, out.err = io.ReadAll(io.LimitReader(conn, (1<<20)+1))
		return
	}
	// Standalone images and pre-sidecar releases still support one-shot mode.
	cmd := exec.CommandContext(ctx, "/usr/local/bin/python", "-I", "-B", "/preview.py", format, strconv.FormatInt(size, 10))
	cmd.Env = []string{
		"OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1", "ARROW_DEFAULT_MEMORY_POOL=system",
		"PREVIEW_DECODE_MIB=" + strconv.Itoa(s.Config.PreviewDecodeMemoryMiB),
	}
	if searching {
		cmd.Args = append(cmd.Args, "search")
	}
	cmd.Stdin = input
	out.stage = "start"
	out.raw, out.err = cmd.Output()
	if state := cmd.ProcessState; state != nil {
		out.stage = "decode"
		out.exit = state.ExitCode()
		out.cpu = state.UserTime() + state.SystemTime()
		if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			out.signal = status.Signal().String()
		}
	}
	return
}
