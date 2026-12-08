package sqlquery

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"spark-control-center/object-storage/internal/storage"
)

const maxResponse = 8 << 20

type clients struct {
	http           *http.Client
	cfg            Config
	catalogMu      sync.Mutex
	catalogRefresh singleflight.Group
	cachedCatalog  catalogSession
	catalogExpires time.Time
}

func newClients(cfg Config) (*clients, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxIdleConnsPerHost = 12
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		roots, rootErr := x509.SystemCertPool()
		if err != nil || rootErr != nil || !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid SQL CA file")
		}
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	}
	client := &http.Client{Transport: transport, Timeout: 195 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return &clients{http: client, cfg: cfg}, nil
}

func (c *clients) request(ctx context.Context, method, endpoint, contentType string, body io.Reader, authenticate func(*http.Request)) ([]byte, int, error) {
	return c.requestBounded(ctx, method, endpoint, contentType, body, authenticate, maxResponse)
}

func (c *clients) requestBounded(ctx context.Context, method, endpoint, contentType string, body io.Reader, authenticate func(*http.Request), limit int) ([]byte, int, error) {
	r, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, 0, err
	}
	if authenticate != nil {
		authenticate(r)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Accept", "application/json")
	response, err := c.http.Do(r)
	if err != nil {
		return nil, 0, errors.New("upstream request failed")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil || len(raw) > limit {
		return nil, response.StatusCode, errors.New("upstream response exceeds byte budget")
	}
	return raw, response.StatusCode, nil
}

type objectAccess struct {
	Scope, Action, Resource string
	ViewVersion             int    `json:"viewVersion,omitempty"`
	MetadataTable           string `json:"metadataTable,omitempty"`
	BranchTable             string `json:"branchTable,omitempty"`
}

type statementPlan struct {
	Kind          string
	Value         string
	Access        []objectAccess
	StatementType string            `json:"statementType,omitempty"`
	Targets       []statementTarget `json:"targets,omitempty"`
	Operation     string            `json:"operation,omitempty"`
	References    []auditReference  `json:"references,omitempty"`
	Risks         []statementRisk   `json:"risks,omitempty"`
	Rewrite       string            `json:"-"`
}

type auditReference struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

var auditReferenceValue = regexp.MustCompile("^[a-zA-Z0-9_.:+ -]{1,128}$")
var branchAlias = regexp.MustCompile("^branch_[a-z_][a-z0-9_-]{0,120}$")

func branchBase(alias string) (string, bool) {
	at := strings.LastIndexByte(alias, '.')
	if at < 1 || !branchAlias.MatchString(alias[at+1:]) || !validTable(alias[:at]) {
		return "", false
	}
	return alias[:at], true
}

type statementTarget struct {
	Type     string `json:"type"`
	Resource string `json:"resource"`
	UUID     string `json:"uuid,omitempty"`
}

type parseFailure struct {
	status       int
	message      string
	line, column int
}

func (err parseFailure) Error() string { return err.message }

func planningStatus(err error) int {
	var failure parseFailure
	if errors.As(err, &failure) {
		return failure.status
	}
	return http.StatusServiceUnavailable
}

func (c *clients) parse(ctx context.Context, sql string, scope planningContext) (statementPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	temps := make([]string, 0, len(scope.tempViews))
	for name := range scope.tempViews {
		temps = append(temps, name)
	}
	raw, status, err := c.request(ctx, http.MethodPost, "http://127.0.0.1:18083/parse", "text/plain", strings.NewReader(sql), func(r *http.Request) {
		r.Header.Set("X-Sql-Namespace", scope.namespace)
		r.Header.Set("X-Sql-Catalog", c.cfg.catalogName())
		r.Header.Set("X-Sql-Temp-Views", strings.Join(temps, ","))
	})
	if err != nil {
		return statementPlan{}, parseFailure{status: 503, message: "Spark SQL parser unavailable"}
	}
	switch status {
	case 400:
		var position struct {
			Line, Column int
			Detail       string
		}
		_ = json.Unmarshal(raw, &position)
		message := "Invalid Spark SQL syntax"
		if position.Detail != "" {
			message += ": " + limitText(redactDiagnostic(position.Detail), 300)
		}
		return statementPlan{}, parseFailure{status: 400, message: message, line: position.Line, column: position.Column}
	case 422:
		return statementPlan{}, parseFailure{status: 422, message: "SQL capability unavailable: " + string(raw)}
	case 500:
		return statementPlan{}, parseFailure{status: 503, message: "Spark SQL parser failed"}
	case 200:
	default:
		return statementPlan{}, parseFailure{status: 503, message: "Spark SQL parser unavailable"}
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	kind, value, _ := strings.Cut(lines[0], "\t")
	out := statementPlan{Kind: kind, Value: value, Access: []objectAccess{}}
	if (kind != "query" && kind != "metadata" && kind != "command" && kind != "use" && kind != "temp") ||
		(kind == "use" && (!c.cfg.ownsResource(value) || value != c.cfg.catalogName() && !validNamespace(value))) ||
		(kind == "temp" && !catalogName.MatchString(value)) || len(lines) > 105 {
		return statementPlan{}, errors.New("invalid parser response")
	}
	for _, line := range lines[1:] {
		fields := strings.Split(line, "\t")
		if len(fields) == 2 && fields[0] == "rewrite" && out.Rewrite == "" {
			raw, err := base64.StdEncoding.DecodeString(fields[1])
			if err != nil || len(raw) == 0 || len(raw) > 32768 {
				return statementPlan{}, errors.New("invalid parser rewrite")
			}
			out.Rewrite = string(raw)
			continue
		}
		if len(fields) == 2 && fields[0] == "statement" && userName.MatchString(fields[1]) && out.StatementType == "" {
			out.StatementType = fields[1]
			continue
		}
		if len(fields) == 2 && fields[0] == "operation" && catalogName.MatchString(fields[1]) && out.Operation == "" {
			out.Operation = fields[1]
			continue
		}
		if len(fields) != 3 {
			return statementPlan{}, errors.New("invalid parser response")
		}
		if fields[0] != "reference" && fields[0] != "temp" && !c.cfg.ownsResource(fields[2]) {
			return statementPlan{}, errors.New("parser returned a resource outside the configured catalog")
		}
		if fields[0] == "risk" {
			risk := statementRisk{Kind: fields[1], Resource: fields[2]}
			if !validRisk(risk) || len(out.Risks) >= 8 || slices.Contains(out.Risks, risk) {
				return statementPlan{}, errors.New("invalid parser risk")
			}
			out.Risks = append(out.Risks, risk)
			continue
		}
		if fields[0] == "reference" && userName.MatchString(fields[1]) && auditReferenceValue.MatchString(fields[2]) && len(out.References) < 32 {
			out.References = append(out.References, auditReference{Kind: fields[1], Value: fields[2]})
			continue
		}
		if fields[0] == "target" {
			switch fields[1] {
			case "namespace":
				if !validNamespace(fields[2]) {
					return statementPlan{}, errors.New("invalid parser namespace target")
				}
			case "table", "view", "renameFrom", "renameTo", "replace", "replaceOrCreate":
				if !validTable(fields[2]) {
					return statementPlan{}, errors.New("invalid parser table target")
				}
			default:
				return statementPlan{}, errors.New("invalid parser target")
			}
			out.Targets = append(out.Targets, statementTarget{Type: fields[1], Resource: fields[2]})
			continue
		}
		if fields[0] == "metadataTable" && fields[1] == "read" {
			base, ok := metadataBase(fields[2])
			if !ok {
				return statementPlan{}, errors.New("invalid Iceberg metadata relation")
			}
			for _, action := range []string{"read", "metadataRead"} {
				out.Access = append(out.Access, objectAccess{Scope: "table", Action: action, Resource: base, MetadataTable: fields[2]})
			}
			continue
		}
		if fields[0] == "branchTable" {
			base, ok := branchBase(fields[2])
			if !ok {
				return statementPlan{}, errors.New("invalid Iceberg branch target")
			}
			if !validBranchAction(fields[1]) {
				return statementPlan{}, errors.New("invalid Iceberg branch action")
			}
			action := "branchWrite"
			if fields[1] == "read" {
				action = "snapshotRead"
			}
			for _, required := range []string{fields[1], action} {
				out.Access = append(out.Access, objectAccess{Scope: "table", Action: required, Resource: base, BranchTable: fields[2]})
			}
			continue
		}
		if !validAccess(fields[0], fields[1], fields[2]) &&
			!(fields[0] == "temp" && fields[1] == "read" && catalogName.MatchString(fields[2])) {
			return statementPlan{}, errors.New("invalid parser response")
		}
		out.Access = append(out.Access, objectAccess{Scope: fields[0], Action: fields[1], Resource: fields[2]})
	}
	if out.StatementType == "CallStatement" {
		if _, err := out.procedureBinding(); err != nil {
			return statementPlan{}, err
		}
		if out.Access[0].Action == "deleteOrphanFiles" && !c.cfg.EnableOrphanFiles {
			return out, parseFailure{status: 422, message: "SQL capability unavailable: orphan file deletion is disabled; use dry_run => true to preview"}
		}
	} else if out.Rewrite != "" && out.StatementType != "ShowCatalogs" && out.StatementType != "ShowCurrentNamespace" {
		return statementPlan{}, errors.New("unexpected parser rewrite")
	}
	return out, nil
}

func (plan statementPlan) procedureBinding() (string, error) {
	if plan.StatementType != "CallStatement" {
		return "-", nil
	}
	if plan.Kind != "metadata" || !safeName.MatchString(plan.Operation) || len(plan.Access) != 1 ||
		plan.Access[0].Scope != "table" || !validTable(plan.Access[0].Resource) {
		return "", errors.New("invalid Iceberg procedure binding")
	}
	return plan.Operation + "@" + withoutCatalog(plan.Access[0].Resource), nil
}

type catalogSession struct {
	client *clients
	token  string
	prefix string
}

type catalogFailure int

func (e catalogFailure) Error() string { return fmt.Sprintf("Polaris operation failed (%d)", e) }

func isCatalogNotFound(err error) bool {
	var status catalogFailure
	return errors.As(err, &status) && status == http.StatusNotFound
}

func (c *clients) catalog(ctx context.Context) (catalogSession, error) {
	c.catalogMu.Lock()
	cached, valid := c.cachedCatalog, time.Now().Before(c.catalogExpires)
	c.catalogMu.Unlock()
	if valid {
		return cached, nil
	}
	result := c.catalogRefresh.DoChan("polaris", func() (any, error) {
		c.catalogMu.Lock()
		cached, valid := c.cachedCatalog, time.Now().Before(c.catalogExpires)
		c.catalogMu.Unlock()
		if valid {
			return cached, nil
		}
		refresh, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		current, expiry, err := c.refreshCatalog(refresh)
		if err == nil {
			c.catalogMu.Lock()
			c.cachedCatalog, c.catalogExpires = current, expiry
			c.catalogMu.Unlock()
		}
		return current, err
	})
	select {
	case <-ctx.Done():
		return catalogSession{}, ctx.Err()
	case answer := <-result:
		return answer.Val.(catalogSession), answer.Err
	}
}

func (c *clients) refreshCatalog(ctx context.Context) (catalogSession, time.Time, error) {
	fail := errors.New("Polaris principal or catalog is unavailable")
	issued := time.Now()
	resp, status, err := c.request(ctx, http.MethodPost, c.cfg.Polaris+"/v1/oauth/tokens", "application/x-www-form-urlencoded",
		strings.NewReader(url.Values{"grant_type": {"client_credentials"}, "client_id": {c.cfg.PolarisID}, "client_secret": {c.cfg.PolarisSecret}, "scope": {"PRINCIPAL_ROLE:" + c.cfg.PolarisRole}}.Encode()),
		func(r *http.Request) { r.Header.Set("Polaris-Realm", c.cfg.Realm) })
	var token struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err != nil || status != 200 || json.Unmarshal(resp, &token) != nil || token.AccessToken == "" {
		return catalogSession{}, time.Time{}, fail
	}
	s := catalogSession{client: c, token: token.AccessToken}
	var config struct {
		Overrides map[string]string `json:"overrides"`
		Defaults  map[string]string `json:"defaults"`
	}
	if err := s.get(ctx, "/v1/config?"+url.Values{"warehouse": {c.cfg.Warehouse}}.Encode(), &config); err != nil {
		return catalogSession{}, time.Time{}, fail
	}
	s.prefix = config.Overrides["prefix"]
	if s.prefix == "" {
		s.prefix = config.Defaults["prefix"]
	}
	if s.prefix == "" {
		s.prefix = c.cfg.Warehouse
	}
	if !userName.MatchString(s.prefix) {
		return catalogSession{}, time.Time{}, fail
	}
	lifetime := time.Duration(min(token.ExpiresIn, 86400)) * time.Second
	expiry := issued.Add(lifetime - min(time.Minute, lifetime/4))
	return s, expiry, nil
}

func (s catalogSession) get(ctx context.Context, endpoint string, out any) error {
	return s.call(ctx, http.MethodGet, endpoint, nil, out)
}

func (s catalogSession) call(ctx context.Context, method, endpoint string, input, out any) error {
	return s.callBounded(ctx, method, endpoint, input, out, maxResponse)
}

func (s catalogSession) callBounded(ctx context.Context, method, endpoint string, input, out any, limit int) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	raw, status, err := s.client.requestBounded(ctx, method, s.client.cfg.Polaris+endpoint, "application/json", body, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+s.token)
		r.Header.Set("Polaris-Realm", s.client.cfg.Realm)
	}, limit)
	if err != nil || status/100 != 2 || (out != nil && json.Unmarshal(raw, out) != nil) {
		return catalogFailure(status)
	}
	return nil
}

type TableInfo struct {
	UUID              string `json:"table-uuid"`
	CurrentSchemaID   int    `json:"current-schema-id"`
	CurrentSnapshotID *int64 `json:"current-snapshot-id"`
	DefaultSpecID     int    `json:"default-spec-id"`
	Comment           string `json:"comment,omitempty"`
	Schemas           []struct {
		ID     int `json:"schema-id"`
		Fields []struct {
			ID       int             `json:"id"`
			Name     string          `json:"name"`
			Type     json.RawMessage `json:"type"`
			Required bool            `json:"required"`
			Doc      string          `json:"doc"`
		} `json:"fields"`
	} `json:"schemas"`
	PartitionSpecs []struct {
		ID     int `json:"spec-id"`
		Fields []struct {
			Name      string `json:"name"`
			SourceID  int    `json:"source-id"`
			Transform string `json:"transform"`
		} `json:"fields"`
	} `json:"partition-specs"`
}

func (s catalogSession) table(ctx context.Context, name string) (TableInfo, error) {
	if !validTable(name) || !s.client.cfg.ownsResource(name) {
		return TableInfo{}, errors.New("invalid catalog identifier")
	}
	var out struct {
		Metadata struct {
			TableInfo
			Properties map[string]string `json:"properties"`
		} `json:"metadata"`
	}
	err := s.get(ctx, s.tablePath(name), &out)
	if err == nil && !uuidPattern.MatchString(out.Metadata.UUID) {
		err = errors.New("table identity missing")
	}
	out.Metadata.Comment = out.Metadata.Properties["comment"]
	return out.Metadata.TableInfo, err
}

func (c *clients) engine(ctx context.Context, p Profile, method, endpoint string, input, output any) (int, error) {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	raw, status, err := c.request(ctx, method, c.cfg.Kyuubi+"/api/v1"+endpoint, "application/json", body,
		func(r *http.Request) { r.SetBasicAuth(p.KyuubiUser, c.engineToken(p.KyuubiUser, time.Now())) })
	if err != nil || status/100 != 2 {
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		return status, fmt.Errorf("Kyuubi request failed (%d)", status)
	}
	if output != nil && json.Unmarshal(raw, output) != nil {
		return status, errors.New("invalid Kyuubi response")
	}
	return status, nil
}

func (c *clients) checkKyuubiAuth(ctx context.Context, p Profile) error {
	_, status, _ := c.request(ctx, http.MethodGet, c.cfg.Kyuubi+"/api/v1/sessions/count", "", nil,
		func(r *http.Request) { r.SetBasicAuth(p.KyuubiUser, "invalid") })
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return nil
	case status/100 == 2:
		return fmt.Errorf("Kyuubi REST accepted invalid credentials (HTTP %d); configure CUSTOM authentication", status)
	case status != 0:
		return fmt.Errorf("Kyuubi REST authentication check returned HTTP %d; verify the REST service URL", status)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("Kyuubi REST authentication check timed out")
	default:
		return errors.New("Could not reach Kyuubi REST; verify the service URL and connectivity")
	}
}

func (c *clients) engineToken(username string, now time.Time) string {
	expiry := fmt.Sprint(now.Add(45 * time.Second).Unix())
	mac := hmac.New(sha256.New, []byte(c.cfg.SigningKey))
	fmt.Fprintf(mac, "spark-console-kyuubi-v1\n%s\n%s", username, expiry)
	return expiry + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

type resultPage struct {
	Rows [][]json.RawMessage `json:"rows"`
}

func (c *clients) result(ctx context.Context, method, id string, page int, body io.Reader) ([]byte, error) {
	target := fmt.Sprintf("/internal/sql-results/%s/%06d.json", id, page)
	raw, _, err := c.resultRequest(ctx, method, target, body)
	return raw, err
}

func (c *clients) deleteResult(ctx context.Context, id string) (bool, error) {
	_, status, err := c.resultRequest(ctx, http.MethodDelete, "/internal/sql-results/"+id, nil)
	if err == nil && status != http.StatusAccepted && status != http.StatusNoContent {
		err = errors.New("unexpected result cleanup response")
	}
	return status == http.StatusNoContent, err
}

func (c *clients) resultRequest(ctx context.Context, method, target string, body io.Reader) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, status, err := c.request(ctx, method, c.cfg.StorageURL+target, "application/json", body, func(r *http.Request) {
		r.Header.Set(storage.ResultHeader, storage.Sign([]byte(c.cfg.SigningKey), storage.Claims{
			ID: "sql-gateway", Tenant: "internal", Audience: storage.ResultAudience,
			Method: method, Target: target, Expires: time.Now().Add(45 * time.Second).Unix(),
		}))
	})
	if err != nil || status/100 != 2 || len(raw) > storage.MaxResultPage {
		return nil, status, errors.New("private result storage unavailable")
	}
	return raw, status, nil
}

func (c *clients) put(ctx context.Context, id string, page int, raw []byte) error {
	_, err := c.result(ctx, http.MethodPut, id, page, bytes.NewReader(raw))
	return err
}

func (c *clients) read(ctx context.Context, id string, page int) (resultPage, error) {
	var out resultPage
	data, err := c.result(ctx, http.MethodGet, id, page, nil)
	if err != nil || json.Unmarshal(data, &out) != nil {
		return resultPage{}, errors.New("invalid query result")
	}
	return out, nil
}
