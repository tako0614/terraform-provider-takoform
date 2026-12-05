package hostv1

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

const maxResponseBytes = 8 << 20

var (
	ErrDiscoveryRequired     = errors.New("takoform v1: successful discovery is required")
	ErrDiscoveryRootMismatch = errors.New("takoform v1: discovered API root differs from the configured root")
)

// Client negotiates one Host's API root and is safe for concurrent use. Each
// mutation is sent once, with its caller-supplied idempotency key where required.
type Client struct {
	endpoint   string
	token      string
	httpClient *http.Client
	options    Options

	mu        sync.RWMutex
	discovery *discoveredHost
}

type discoveredHost struct {
	base            string
	maxRequestBytes int64
	maxPageSize     int64
	bearer          bool
	publicForms     bool
	publicOfferings bool
}

// New constructs a client with an optional loopback policy. The supplied HTTP
// client is copied so redirects are disabled without changing its other users.
// Authentication on the copied client uses only the configured Bearer token.
func New(endpoint, token string, httpClient *http.Client, options ...Options) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	clientCopy := *httpClient
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	clientCopy.Jar = nil
	c := &Client{endpoint: endpoint, token: token, httpClient: &clientCopy}
	for _, option := range options {
		c.options = option
	}
	return c
}

// Discover reads public discovery at the endpoint's origin. API requests use
// the latest successfully validated root.
func (c *Client) Discover(ctx context.Context) (Discovery, error) {
	return c.discover(ctx, "")
}

// DiscoverAtRoot checks the discovered root against the caller's exact root
// before enabling API requests, including when both roots share an origin.
func (c *Client) DiscoverAtRoot(ctx context.Context, expectedRoot string) (Discovery, error) {
	if expectedRoot == "" {
		return Discovery{}, ErrDiscoveryRootMismatch
	}
	return c.discover(ctx, expectedRoot)
}

func (c *Client) discover(ctx context.Context, expectedRoot string) (Discovery, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Discovery{}, err
	}

	origin, err := parseExactURL(c.endpoint, c.options.AllowInsecureLoopback, false)
	if err != nil {
		return Discovery{}, err
	}
	r, err := c.do(ctx, request{method: http.MethodGet}, origin.Scheme+"://"+origin.Host+DiscoveryPath)
	if err != nil {
		return Discovery{}, err
	}
	if r.status != http.StatusOK {
		return Discovery{}, r.problem()
	}
	var d Discovery
	if err := r.decode(&d); err != nil {
		return Discovery{}, err
	}
	if err := validateDiscoveryExtensions(d.Extensions); err != nil {
		return Discovery{}, err
	}

	base, err := parseExactURL(d.BaseURL, c.options.AllowInsecureLoopback, false)
	if err != nil || strings.HasSuffix(d.BaseURL, "/") || !sameOrigin(origin, base) {
		return Discovery{}, errors.New("takoform v1: invalid discovery baseUrl")
	}
	if d.API != APIVersion {
		return Discovery{}, errors.New("takoform v1: unexpected discovery api")
	}
	bearer := slices.ContainsFunc(d.Authentication.Schemes, func(scheme string) bool {
		return strings.EqualFold(scheme, "Bearer")
	})
	if d.Login && !slices.Contains(d.Authentication.Schemes, "Bearer") {
		return Discovery{}, errors.New("takoform v1: direct login requires an advertised Bearer scheme")
	}
	if expectedRoot != "" && d.BaseURL != expectedRoot {
		return Discovery{}, ErrDiscoveryRootMismatch
	}
	validated := &discoveredHost{
		base: d.BaseURL, bearer: bearer, maxRequestBytes: d.Limits.MaxRequestBytes,
		maxPageSize: d.Limits.MaxPageSize, publicForms: d.PublicForms,
		publicOfferings: d.Settlement != nil && d.Settlement.PublicOfferings,
	}
	c.discovery = validated
	return d, nil
}

type access uint8

const (
	protected access = iota
	public
	formsCatalog
	offeringsCatalog
)

type request struct {
	method, path            string
	query                   url.Values
	access                  access
	input                   any
	key                     string
	generation              *int64
	paymentCredential       string
	body                    []byte
	bearer                  string
	mutation                bool
	idempotencyOptional     bool
	trackAmbiguousTransport bool
}

type response struct {
	status int
	header http.Header
	body   []byte
	target *url.URL
}

func (r response) decode(out any) error {
	media, params, err := mime.ParseMediaType(r.header.Get("Content-Type"))
	if err != nil || media != "application/json" ||
		params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") {
		return errors.New("takoform v1: expected application/json response")
	}
	if err := decodeWire(r.body, out, r.target.Scheme == "http"); err != nil {
		return fmt.Errorf("takoform v1: malformed response: %w", err)
	}
	return nil
}

func (c *Client) api(ctx context.Context, req request, out any, statuses ...int) (response, error) {
	c.mu.RLock()
	host := c.discovery
	c.mu.RUnlock()
	if host == nil {
		return response{}, ErrDiscoveryRequired
	}

	req.mutation = req.method != http.MethodGet
	if req.mutation && req.access != public && !req.idempotencyOptional && !idempotencyPattern.MatchString(req.key) {
		return response{}, errors.New("takoform v1: invalid Idempotency-Key")
	}
	if req.generation != nil && !validGeneration(*req.generation) {
		return response{}, errors.New("takoform v1: invalid Expected-Generation")
	}
	if req.paymentCredential != "" && !validHeaderValue(req.paymentCredential) {
		return response{}, errors.New("takoform v1: invalid Payment-Credential")
	}
	isPublic := req.access == public || req.access == formsCatalog && host.publicForms ||
		req.access == offeringsCatalog && host.publicOfferings
	if !isPublic && host.bearer && c.token != "" {
		if !bearerPattern.MatchString(c.token) {
			return response{}, errors.New("takoform v1: invalid Bearer token")
		}
		req.bearer = c.token
	}
	if req.input != nil {
		var err error
		req.body, err = jsonv2.Marshal(req.input)
		if err != nil {
			return response{}, errors.New("takoform v1: request is not valid JSON")
		}
		if int64(len(req.body)) > host.maxRequestBytes {
			return response{}, errors.New("takoform v1: request exceeds advertised maxRequestBytes")
		}
	}
	if limit := req.query.Get("limit"); limit != "" {
		n, _ := strconv.ParseInt(limit, 10, 64) // validated by pageQuery
		if n > host.maxPageSize {
			return response{}, errors.New("takoform v1: limit exceeds advertised maxPageSize")
		}
	}
	target := host.base + req.path
	if query := req.query.Encode(); query != "" {
		target += "?" + query
	}

	r, err := c.do(ctx, req, target)
	if err != nil {
		return response{}, err
	}
	if !slices.Contains(statuses, r.status) {
		return response{}, r.problem()
	}
	if r.status == http.StatusNoContent && len(r.body) != 0 {
		return response{}, errors.New("takoform v1: unexpected body on HTTP 204")
	}
	if out != nil && r.status != http.StatusNoContent {
		if err := r.decode(out); err != nil {
			return response{}, err
		}
	}
	return r, nil
}

func (c *Client) do(ctx context.Context, req request, target string) (response, error) {
	var body io.Reader
	if req.body != nil {
		body = bytes.NewReader(req.body)
	} else if req.mutation {
		// A non-rewindable body also prevents transport replay of empty
		// mutations. Decoded content still has zero octets.
		body = emptyReader{}
	}
	r, err := http.NewRequestWithContext(ctx, req.method, target, body)
	if err != nil {
		return response{}, errors.New("takoform v1: invalid request target")
	}
	r.GetBody = nil
	r.Header.Set("Accept", "application/json")
	if req.body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if req.bearer != "" {
		r.Header.Set("Authorization", "Bearer "+req.bearer)
	}
	if req.key != "" {
		r.Header.Set("Idempotency-Key", req.key)
	}
	if req.generation != nil {
		r.Header.Set("Expected-Generation", strconv.FormatInt(*req.generation, 10))
	}
	if req.paymentCredential != "" {
		r.Header.Set("Payment-Credential", req.paymentCredential)
	}
	res, err := c.httpClient.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		return response{}, wrapTransportError(req, fmt.Errorf("takoform v1: HTTP request failed: %w", err))
	}
	defer res.Body.Close()
	if res.ContentLength > maxResponseBytes {
		return response{}, wrapTransportError(req, errors.New("takoform v1: response exceeds 8 MiB"))
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		return response{}, wrapTransportError(req, fmt.Errorf("takoform v1: failed to read response: %w", err))
	}
	if len(data) > maxResponseBytes {
		return response{}, wrapTransportError(req, errors.New("takoform v1: response exceeds 8 MiB"))
	}
	return response{status: res.StatusCode, header: res.Header, body: data, target: r.URL}, nil
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

func validHeaderValue(value string) bool {
	if strings.TrimSpace(value) != value {
		return false
	}
	for _, r := range value {
		if r < ' ' || r > '~' {
			return false
		}
	}
	return true
}

type queryFilter struct {
	name, value, rule string
}

func pageQuery(page PageOptions, filters ...queryFilter) (url.Values, error) {
	query := make(url.Values, 2+len(filters))
	if page.Limit != 0 {
		if !validPositiveInteger(page.Limit) {
			return nil, errors.New("takoform v1: invalid page limit")
		}
		query.Set("limit", strconv.FormatInt(page.Limit, 10))
	}
	if page.Cursor != nil {
		if !utf8.ValidString(*page.Cursor) {
			return nil, errors.New("takoform v1: invalid page cursor")
		}
		query.Set("cursor", *page.Cursor)
	}
	for _, filter := range filters {
		if filter.value == "" {
			continue
		}
		if !validString(filter.rule, filter.value, false) {
			return nil, fmt.Errorf("takoform v1: invalid %s filter", filter.name)
		}
		query.Set(filter.name, filter.value)
	}
	return query, nil
}

func listPage[T any](ctx context.Context, c *Client, path string, access access, page PageOptions, ref *string, filters ...queryFilter) (Page[T], error) {
	query, err := pageQuery(page, filters...)
	if err != nil {
		return Page[T]{}, err
	}
	if ref != nil {
		if !validString("reference", *ref, false) {
			return Page[T]{}, errors.New("takoform v1: invalid clientReference filter")
		}
		query.Set("clientReference", *ref)
	}
	var result Page[T]
	_, err = c.api(ctx, request{method: http.MethodGet, path: path, access: access, query: query}, &result, http.StatusOK)
	if err != nil {
		return Page[T]{}, err
	}
	return result, nil
}

func (c *Client) Me(ctx context.Context) (PrincipalInfo, error) {
	var result PrincipalInfo
	_, err := c.api(ctx, request{method: http.MethodGet, path: "/me"}, &result, http.StatusOK)
	return result, err
}

func (c *Client) ListForms(ctx context.Context, page PageOptions) (Page[FormSupport], error) {
	return listPage[FormSupport](ctx, c, "/forms", formsCatalog, page, nil)
}

// ListAllForms traverses the catalog until the Host returns a null cursor.
func (c *Client) ListAllForms(ctx context.Context) ([]FormSupport, error) {
	return c.collectForms(ctx, "")
}

// GetFormSupport looks up one exact Form identity in the catalog.
func (c *Client) GetFormSupport(ctx context.Context, formURL string) (FormSupport, error) {
	if err := ValidateExactURL(formURL, false); err != nil {
		return FormSupport{}, err
	}
	forms, err := c.collectForms(ctx, formURL)
	if err != nil {
		return FormSupport{}, err
	}
	if len(forms) == 0 {
		return FormSupport{}, &ProblemError{StatusCode: http.StatusNotFound, Type: ProblemNotFound}
	}
	return forms[0], nil
}

func (c *Client) collectForms(ctx context.Context, formURL string) ([]FormSupport, error) {
	forms := []FormSupport{}
	seen := make(map[string]bool)
	var page PageOptions
	for {
		result, err := listPage[FormSupport](ctx, c, "/forms", formsCatalog, page, nil, queryFilter{"form", formURL, "exact"})
		if err != nil {
			return nil, err
		}
		if formURL == "" {
			forms = append(forms, result.Items...)
		} else {
			for _, item := range result.Items {
				if item.Form == formURL {
					return []FormSupport{item}, nil
				}
			}
		}
		if result.NextCursor == nil {
			return forms, nil
		}
		if seen[*result.NextCursor] {
			return nil, errors.New("takoform v1: repeated forms cursor")
		}
		page.Cursor = result.NextCursor
		seen[*page.Cursor] = true
	}
}
