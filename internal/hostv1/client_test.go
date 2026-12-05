package hostv1_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

const (
	origin = "https://host.example"
	root   = origin + "/api"
	token  = "test-host-token"
	key    = "intent:1234567890"
	form   = "https://forms.example/v1/Widget/"
	iface  = "https://interfaces.example/Consumer"
	meter  = "https://meters.example/v1/byte-hours"
	method = "https://payments.example/checkout"
	ts     = "2026-12-04T10:00:00Z"
	end    = "2026-12-05T10:00:00Z"

	discovery  = `{"api":"takoform.com/v1","baseUrl":"` + root + `","name":"Example","documentation":"https://docs.example/help?view=api#start","authentication":{"schemes":["Bearer"]},"publicForms":false,"login":true,"privateInputs":true,"extensions":{},"limits":{"maxRequestBytes":4096,"maxPageSize":25,"replayWindowSeconds":300},"futureField":{"on":true}}`
	support    = `{"form":"` + form + `","update":true,"privateInputs":true,"interfaces":["` + iface + `"]}`
	principal  = `{"principal":"org-1","label":"Example","sessionId":"session-1","actor":"person-1"}`
	resource   = `{"uid":"res-1","form":"` + form + `","name":"widget","clientReference":"ref","generation":2,"confirmed":{"generation":2,"spec":{"size":1}},"observedAt":"` + ts + `","phase":"idle","spec":{"size":1},"observed":{},"output":{},"lastOperation":"op-1","lastError":null,"createdAt":"` + ts + `"}`
	session    = `{"id":"session-1","principal":"org-1","label":null,"actor":"person-1","clientName":"Terraform","createdAt":"` + ts + `","lastUsedAt":null,"expiresAt":null,"current":true}`
	pollSecret = "test-poll-secret-abcdefghijklmnopqrstuvwxyz"
	pending    = `{"id":"attempt-1","status":"pending","verificationUrl":"` + origin + `/verify?challenge=one#confirm","userCode":"FR8JK","pollSecret":"` + pollSecret + `","expiresAt":"` + end + `","pollIntervalSeconds":2}`
	approved   = `{"id":"attempt-1","status":"approved","session":` + session + `,"credential":{"scheme":"Bearer","token":"0123456789_ABCDEFGHIJKLMNOPQRSTUVWXYZ"}}`
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func resp(status int, body string) *http.Response {
	r := &http.Response{StatusCode: status, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func page(items, cursor string) string {
	return `{"items":[` + items + `],"nextCursor":` + cursor + `}`
}

func operation(action string, generation int, status string, reconciling bool, effect, extra string) string {
	return fmt.Sprintf(`{"id":"op-1","resourceUid":"res-1","action":%q,"generation":%d,"status":%q,"reconciling":%t,"effect":%q,"createdAt":%q,"updatedAt":%q%s}`,
		action, generation, status, reconciling, effect, ts, ts, extra)
}

func problem(kind hostv1.ProblemType, status int, extra string) string {
	return fmt.Sprintf(`{"type":%q,"title":"Host refused request","detail":"Try again later","status":%d%s}`, kind, status, extra)
}

type exchange struct {
	method, path string
	query        url.Values
	body         string
	public       bool
	key, gen     string
	credential   string
	status       int
	reply        string
	retryAfter   string
}

func scripted(t *testing.T, doc string, steps ...exchange) *hostv1.Client {
	t.Helper()
	steps = append([]exchange{{method: "GET", path: hostv1.DiscoveryPath, public: true, status: 200, reply: doc}}, steps...)
	var calls int
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if calls == len(steps) {
			t.Fatalf("unexpected %s %s", r.Method, r.URL)
		}
		step := steps[calls]
		calls++
		checkExchange(t, r, step)
		out := resp(step.status, step.reply)
		if step.retryAfter != "" {
			out.Header.Set("Retry-After", step.retryAfter)
		}
		if step.status >= 400 {
			out.Header.Set("Content-Type", "application/problem+json")
		}
		return out, nil
	})
	t.Cleanup(func() {
		if calls != len(steps) {
			t.Errorf("got %d requests, want %d", calls, len(steps))
		}
	})
	client := hostv1.New(origin, token, &http.Client{Transport: rt})
	if _, err := client.DiscoverAtRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	return client
}

func checkExchange(t *testing.T, r *http.Request, e exchange) {
	t.Helper()
	if r.Method != e.method || r.URL.Scheme+"://"+r.URL.Host != origin || r.URL.EscapedPath() != e.path ||
		r.URL.RawQuery != e.query.Encode() {
		t.Fatalf("got %s %s, want %s %s query %s", r.Method, r.URL, e.method, e.path, e.query.Encode())
	}
	auth := "Bearer " + token
	if e.public {
		auth = ""
		if _, exists := r.Header["Authorization"]; exists {
			t.Fatal("sent Authorization on public route")
		}
	}
	headers := map[string]string{
		"Accept": "application/json", "Authorization": auth, "Idempotency-Key": e.key,
		"Expected-Generation": e.gen, "Payment-Credential": e.credential, "Content-Type": "",
	}
	if e.body != "" {
		headers["Content-Type"] = "application/json"
	}
	for h, want := range headers {
		if got := r.Header.Get(h); got != want {
			t.Errorf("header %s: got %q want %q", h, got, want)
		}
	}
	if r.GetBody != nil || e.method != "GET" && (r.Body == nil || r.Body == http.NoBody) {
		t.Error("request can be implicitly replayed")
	}
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if e.body == "" {
		if len(body) != 0 {
			t.Fatalf("unexpected request body %s", body)
		}
		return
	}
	var got, want any
	if json.Unmarshal(body, &got) != nil || json.Unmarshal([]byte(e.body), &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("body: got %s want %s", body, e.body)
	}
}

func TestDiscoveryValidation(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		wantErr   bool
	}{
		{"valid", discovery, false},
		{"wrong api", strings.Replace(discovery, "takoform.com/v1", "takoform.com/v2", 1), true},
		{"cross origin", strings.Replace(discovery, root, "https://other.example/api", 1), true},
		{"base slash", strings.Replace(discovery, root, root+"/", 1), true},
		{"encoded separator", strings.Replace(discovery, root, origin+"/something%2f..", 1), true},
		{"dot segment", strings.Replace(discovery, root, root+"/%2e", 1), true},
		{"userinfo", strings.Replace(discovery, root, "https://user@host.example/api", 1), true},
		{"base query", strings.Replace(discovery, root, root+"?", 1), true},
		{"base fragment", strings.Replace(discovery, root, root+"#", 1), true},
		{"unsafe docs", strings.Replace(discovery, "https://docs", "http://docs", 1), true},
		{"null limit", strings.Replace(discovery, `"maxPageSize":25`, `"maxPageSize":null`, 1), true},
		{"fractional limit", strings.Replace(discovery, `"maxPageSize":25`, `"maxPageSize":25.5`, 1), true},
		{"excessive limit", strings.Replace(discovery, `"maxPageSize":25`, `"maxPageSize":9007199254740992`, 1), true},
		{"integral exponent", strings.Replace(discovery, `"maxPageSize":25`, `"maxPageSize":2.5e1`, 1), false},
		{"missing required", strings.Replace(discovery, `"privateInputs":true,`, "", 1), true},
		{"wrong case", strings.Replace(discovery, `"baseUrl":`, `"BaseUrl":`, 1), true},
		{"unknown case variant", strings.Replace(discovery, `"baseUrl":`, `"BaseURL":123,"baseUrl":`, 1), false},
		{"extension key not exact URL", strings.Replace(discovery, `"extensions":{}`, `"extensions":{"future":{}}`, 1), true},
		{"extension value not object", strings.Replace(discovery, `"extensions":{}`, `"extensions":{"https://extensions.example/v1":[]}`, 1), true},
		{"extension value object", strings.Replace(discovery, `"extensions":{}`, `"extensions":{"https://extensions.example/v1":{"enabled":true}}`, 1), false},
		{"no bearer for login", strings.Replace(discovery, `["Bearer"]`, `[]`, 1), true},
		{"duplicate member", strings.Replace(discovery, `"api":`, `"api":"takoform.com/v1","api":`, 1), true},
		{"trailing JSON", discovery + `{}`, true},
		{"invalid UTF-8", strings.Replace(discovery, "Example", "\xff", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				checkExchange(t, r, exchange{method: "GET", path: hostv1.DiscoveryPath, public: true})
				return resp(200, tc.doc), nil
			})
			c := hostv1.New(root, token, &http.Client{Transport: rt})
			d, err := c.Discover(t.Context())
			if (err != nil) != tc.wantErr {
				t.Fatalf("Discover: %+v, %v", d, err)
			}
			if err == nil && (d.API != hostv1.APIVersion || d.BaseURL != root || d.Limits.MaxPageSize != 25) {
				t.Fatalf("wrong discovery: %+v", d)
			}
		})
	}
}

func TestDiscoveryRootAndLoopback(t *testing.T) {
	c := scripted(t, discovery,
		exchange{method: "GET", path: hostv1.DiscoveryPath, public: true, status: 200, reply: discovery},
		exchange{method: "GET", path: "/api/me", status: 200, reply: principal},
	)
	if _, err := c.DiscoverAtRoot(t.Context(), origin+"/another"); !errors.Is(err, hostv1.ErrDiscoveryRootMismatch) {
		t.Fatalf("root mismatch: %v", err)
	}
	if _, err := c.Me(t.Context()); err != nil {
		t.Fatalf("validated cache lost after root mismatch: %v", err)
	}
	for _, endpoint := range []string{"http://localhost", "http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		t.Run(endpoint, func(t *testing.T) {
			var calls int
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != endpoint+hostv1.DiscoveryPath || r.Header.Get("Authorization") != "" {
					t.Fatalf("unexpected discovery request: %s", r.URL)
				}
				return resp(200, strings.Replace(discovery, root, endpoint+"/api", 1)), nil
			})
			h := &http.Client{Transport: rt}
			if _, err := hostv1.New(endpoint, token, h).Discover(t.Context()); err == nil || calls != 0 {
				t.Fatalf("HTTP loopback used without opt-in: %v, %d calls", err, calls)
			}
			if _, err := hostv1.New(endpoint, token, h, hostv1.Options{AllowInsecureLoopback: true}).
				DiscoverAtRoot(t.Context(), endpoint+"/api"); err != nil || calls != 1 {
				t.Fatalf("opted-in loopback: %v, %d calls", err, calls)
			}
		})
	}
}

func TestCoreRoutes(t *testing.T) {
	no := false
	emptyPrivate := map[string]string{}
	ref := ""
	formCursor, resourceCursor := "prev+", "opaque +/"
	spec := map[string]any{"size": 1}
	c := scripted(t, discovery,
		exchange{method: "GET", path: "/api/me", status: 200, reply: principal},
		exchange{method: "GET", path: "/api/forms", query: url.Values{"limit": {"1"}, "cursor": {"prev+"}}, status: 200, reply: page(support, `"next+"`)},
		exchange{method: "POST", path: "/api/resources", key: key, status: 202, retryAfter: "3", body: `{"form":"` + form + `","name":"widget","clientReference":"","spec":{"size":1},"privateInputs":{}}`, reply: operation("create", 1, "pending", false, "none", "")},
		exchange{method: "GET", path: "/api/resources", status: 200, reply: page(resource, "null"), query: url.Values{
			"limit": {"2"}, "cursor": {"opaque +/"}, "name": {"widget"}, "clientReference": {""},
			"form": {form}, "interface": {iface}, "phase": {"idle"}, "references": {"target"}, "allowanceId": {"al-1"},
		}},
		exchange{method: "GET", path: "/api/resources/res-1", status: 200, reply: resource},
		exchange{method: "GET", path: "/api/resources/res-1", query: url.Values{"refresh": {"true"}}, status: 200, reply: resource},
		exchange{method: "PUT", path: "/api/resources/res-1", key: key, gen: "2", status: 204, body: `{"spec":{"size":1}}`},
		exchange{method: "PUT", path: "/api/resources/res-1", key: key, gen: "2", status: 202, retryAfter: "2", body: `{"spec":{"size":1},"force":false,"privateInputs":{}}`, reply: operation("update", 3, "pending", true, "unknown", `,"error":{"code":"execution_failed","message":"Rechecking"}`)},
		exchange{method: "DELETE", path: "/api/resources/res-1", key: key, gen: "3", status: 202, retryAfter: "1", reply: operation("delete", 4, "pending", false, "partial", "")},
		exchange{method: "DELETE", path: "/api/resources/res-1", key: key, gen: "3", status: 200, reply: operation("delete", 4, "succeeded", false, "complete", "")},
		exchange{method: "GET", path: "/api/operations", query: url.Values{"resourceUid": {"res-1"}, "clientReference": {""}, "status": {"succeeded"}}, status: 200, reply: page(operation("delete", 4, "succeeded", false, "complete", ""), "null")},
		exchange{method: "GET", path: "/api/operations/op-1", status: 200, reply: operation("delete", 4, "failed", false, "unknown", `,"error":{"code":"execution_failed","message":"Target unavailable"}`)},
	)
	ctx := t.Context()
	if me, err := c.Me(ctx); err != nil || me.Principal != "org-1" || me.Actor == nil || *me.Actor != "person-1" {
		t.Fatalf("Me: %+v, %v", me, err)
	}
	if p, err := c.ListForms(ctx, hostv1.PageOptions{Limit: 1, Cursor: &formCursor}); err != nil ||
		len(p.Items) != 1 || p.Items[0].Form != form || p.NextCursor == nil || *p.NextCursor != "next+" {
		t.Fatalf("ListForms: %+v, %v", p, err)
	}
	if op, err := c.CreateResource(ctx, hostv1.CreateResourceRequest{
		Form: form, Name: "widget", Spec: spec, IdempotencyKey: key, PrivateInputs: &emptyPrivate, ClientReference: &ref,
	}); err != nil || op.Status != "pending" || op.RetryAfter != 3*time.Second {
		t.Fatalf("CreateResource: %+v, %v", op, err)
	}
	if result, err := c.ListResources(ctx, hostv1.ResourceFilters{
		Name: "widget", ClientReference: &ref, Form: form, Interface: iface, Phase: "idle", References: "target", AllowanceID: "al-1",
	}, hostv1.PageOptions{Limit: 2, Cursor: &resourceCursor}); err != nil || len(result.Items) != 1 || result.NextCursor != nil {
		t.Fatalf("ListResources: %+v, %v", result, err)
	}
	for _, refresh := range []bool{false, true} {
		if r, err := c.GetResource(ctx, "res-1", refresh); err != nil || r.Confirmed == nil || r.Confirmed.Spec["size"] != json.Number("1") {
			t.Fatalf("GetResource: %+v, %v", r, err)
		}
	}
	req := hostv1.UpdateResourceRequest{ExpectedGeneration: 2, IdempotencyKey: key, Spec: spec}
	if op, changed, err := c.UpdateResource(ctx, "res-1", req); err != nil || changed || op != nil {
		t.Fatalf("UpdateResource (no-op): %+v, %t, %v", op, changed, err)
	}
	req.PrivateInputs, req.Force = &emptyPrivate, &no
	if op, changed, err := c.UpdateResource(ctx, "res-1", req); err != nil || !changed || op == nil || !op.Reconciling || op.RetryAfter != 2*time.Second {
		t.Fatalf("UpdateResource (accepted): %+v, %t, %v", op, changed, err)
	}
	for _, status := range []string{"pending", "succeeded"} {
		if op, err := c.DeleteResource(ctx, "res-1", hostv1.DeleteResourceRequest{IdempotencyKey: key, ExpectedGeneration: 3}); err != nil || op.Status != status {
			t.Fatalf("DeleteResource: %+v, %v", op, err)
		}
	}
	if p, err := c.ListOperations(ctx, hostv1.OperationFilters{ResourceUID: "res-1", ClientReference: &ref, Status: "succeeded"}, hostv1.PageOptions{}); err != nil ||
		len(p.Items) != 1 || p.Items[0].Status != "succeeded" {
		t.Fatalf("ListOperations: %+v, %v", p, err)
	}
	if op, err := c.GetOperation(ctx, "op-1"); err != nil || op.Error == nil || op.Status != "failed" {
		t.Fatalf("GetOperation: %+v, %v", op, err)
	}
}

func TestCatalogPagination(t *testing.T) {
	doc := strings.Replace(discovery, `"publicForms":false`, `"publicForms":true`, 1)
	c := scripted(t, doc,
		exchange{method: "GET", path: "/api/forms", public: true, status: 200, reply: page("", `""`)},
		exchange{method: "GET", path: "/api/forms", public: true, query: url.Values{"cursor": {""}}, status: 200, reply: page(support, "null")},
		exchange{method: "GET", path: "/api/forms", public: true, query: url.Values{"form": {form}}, status: 200, reply: page(support, "null")},
		exchange{method: "GET", path: "/api/forms", public: true, query: url.Values{"form": {form + "other"}}, status: 200, reply: page("", "null")},
	)
	all, err := c.ListAllForms(t.Context())
	if err != nil || len(all) != 1 || all[0].Form != form {
		t.Fatalf("ListAllForms: %+v, %v", all, err)
	}
	got, err := c.GetFormSupport(t.Context(), form)
	if err != nil || !got.PrivateInputs {
		t.Fatalf("GetFormSupport: %+v, %v", got, err)
	}
	if _, err := c.GetFormSupport(t.Context(), form+"other"); !hostv1.IsNotFound(err) {
		t.Fatalf("GetFormSupport on absent Form: %v", err)
	}
}

func TestOperationMatrix(t *testing.T) {
	for _, status := range []string{"pending", "succeeded", "failed", "queued"} {
		for _, reconciling := range []bool{false, true} {
			for _, effect := range []string{"none", "partial", "unknown", "complete", "invented"} {
				for _, hasError := range []bool{false, true} {
					extra := ""
					if hasError {
						extra = `,"error":{"code":"execution_failed","message":"Execution failed"}`
					}
					valid := status == "pending" && (reconciling && effect == "unknown" ||
						!reconciling && (effect == "none" || effect == "partial")) ||
						status == "succeeded" && !reconciling && effect == "complete" && !hasError ||
						status == "failed" && !reconciling && hasError &&
							(effect == "none" || effect == "partial" || effect == "unknown")
					body := operation("create", 1, status, reconciling, effect, extra)
					var result hostv1.Operation
					if err := json.Unmarshal([]byte(body), &result); (err == nil) != valid {
						t.Errorf("%s: valid = %t, got error %v", body, valid, err)
					}
				}
			}
		}
	}
	valid := operation("create", 1, "succeeded", false, "complete", "")
	for _, malformed := range []string{
		strings.Replace(valid, `"reconciling":false,`, "", 1),
		strings.Replace(valid, `"generation":1`, `"generation":-1`, 1),
		strings.Replace(valid, `"generation":1`, `"generation":1000000000000000`, 1),
		strings.Replace(valid, `"generation":1`, `"generation":1.25`, 1),
		strings.Replace(valid, ts, "2026-12-04T10:00:00.0000Z", 1),
		operation("create", 1, "succeeded", false, "complete", `,"error":null`), "null",
	} {
		var result hostv1.Operation
		if err := json.Unmarshal([]byte(malformed), &result); err == nil {
			t.Errorf("accepted malformed Operation %s", malformed)
		}
	}
}

func TestProblems(t *testing.T) {
	date := time.Now().Add(5 * time.Minute).UTC().Format(http.TimeFormat)
	c := scripted(t, discovery,
		exchange{method: "DELETE", path: "/api/resources/res-1", key: key, gen: "1", status: 412, reply: problem(hostv1.ProblemGenerationMismatch, 412, `,"currentGeneration":2,"operationId":"op-1"`)},
		exchange{method: "GET", path: "/api/resources/res-1", query: url.Values{"refresh": {"true"}}, status: 409, reply: problem(hostv1.ProblemResourceBusy, 409, `,"operationId":"op-1"`)},
		exchange{method: "GET", path: "/api/me", status: 429, retryAfter: "17", reply: problem(hostv1.ProblemRateLimited, 429, "")},
		exchange{method: "GET", path: "/api/me", status: 503, retryAfter: date, reply: problem(hostv1.ProblemTemporarilyUnavailable, 503, "")},
		exchange{method: "GET", path: "/api/operations/unknown", status: 404, reply: problem("https://host.example/problems/new-type", 404, "")},
		exchange{method: "GET", path: "/api/operations/malformed", status: 404, reply: problem(hostv1.ProblemPaymentFailed, 402, "")},
		exchange{method: "GET", path: "/api/operations/not-found", status: 404, reply: problem(hostv1.ProblemNotFound, 404, "")},
	)
	ctx := t.Context()
	_, err := c.DeleteResource(ctx, "res-1", hostv1.DeleteResourceRequest{IdempotencyKey: key, ExpectedGeneration: 1})
	var p *hostv1.ProblemError
	if !hostv1.IsGenerationMismatch(fmt.Errorf("wrapped: %w", err)) || !errors.As(err, &p) || p.StatusCode != 412 ||
		p.Title != "Host refused request" || p.Detail != "Try again later" || p.OperationID != "op-1" || string(p.Extensions["currentGeneration"]) != "2" {
		t.Fatalf("generation-mismatch: %+v, %v", p, err)
	}
	if _, err := c.GetResource(ctx, "res-1", true); !hostv1.IsResourceBusy(err) {
		t.Fatalf("resource-busy: %v", err)
	}
	if _, err := c.Me(ctx); !hostv1.IsRateLimited(err) || !errors.As(err, &p) || !p.HasRetryAfter || p.RetryAfter != 17*time.Second {
		t.Fatalf("rate-limited: %+v, %v", p, err)
	}
	if _, err := c.Me(ctx); !hostv1.IsTemporarilyUnavailable(err) || !errors.As(err, &p) || p.RetryAfter < 4*time.Minute || p.RetryAfter > 5*time.Minute {
		t.Fatalf("temporarily-unavailable: %+v, %v", p, err)
	}
	if _, err := c.GetOperation(ctx, "unknown"); hostv1.IsNotFound(err) || !errors.As(err, &p) || p.Type != "https://host.example/problems/new-type" {
		t.Fatalf("unknown problem: %+v, %v", p, err)
	}
	if _, err := c.GetOperation(ctx, "malformed"); hostv1.IsNotFound(err) || !errors.As(err, &p) || p.Type != "" {
		t.Fatalf("malformed problem: %+v, %v", p, err)
	}
	if _, err := c.GetOperation(ctx, "not-found"); !hostv1.IsNotFound(err) {
		t.Fatalf("typed not-found problem: %v", err)
	}
}

func TestDirectLoginRoutes(t *testing.T) {
	pollBody := `{"pollSecret":"` + pollSecret + `"}`
	c := scripted(t, discovery,
		exchange{method: "POST", path: "/api/login", public: true, status: 202, retryAfter: "4", body: `{"clientName":"Terraform"}`, reply: pending},
		exchange{method: "POST", path: "/api/login/attempt-1/poll", public: true, status: 202, retryAfter: "0", body: pollBody, reply: `{"id":"attempt-1","status":"pending","expiresAt":"` + end + `"}`},
		exchange{method: "POST", path: "/api/login/attempt-1/poll", public: true, status: 200, body: pollBody, reply: approved},
		exchange{method: "POST", path: "/api/login/attempt-1/poll", public: true, status: 200, body: pollBody, reply: `{"id":"attempt-1","status":"denied"}`},
		exchange{method: "POST", path: "/api/login/attempt-1/poll", public: true, status: 200, body: pollBody, reply: `{"id":"attempt-1","status":"expired"}`},
		exchange{method: "POST", path: "/api/login", public: true, status: 200, body: `{}`, reply: approved},
		exchange{method: "GET", path: "/api/login/sessions", query: url.Values{"limit": {"4"}}, status: 200, reply: page(session, "null")},
		exchange{method: "DELETE", path: "/api/login/sessions/session-1", status: 200, reply: `{"revoked":true}`},
	)
	ctx := t.Context()
	start, err := c.StartLogin(ctx, hostv1.StartLoginRequest{ClientName: "Terraform"})
	if err != nil || start.Pending == nil || start.Pending.PollSecret != pollSecret || start.RetryAfter != 4*time.Second {
		t.Fatalf("StartLogin: %+v, %v", start, err)
	}
	for _, status := range []string{"pending", "approved", "denied", "expired"} {
		got, err := c.PollLogin(ctx, start.ID, start.Pending.PollSecret)
		if err != nil || got.Status != status {
			t.Fatalf("PollLogin: %+v, %v", got, err)
		}
		if status == "approved" && (got.Credential == nil || got.Credential.Scheme != "Bearer" || !got.Session.Current) {
			t.Fatal("missing approved session")
		}
		if status == "pending" && (!got.HasRetryAfter || got.RetryAfter != 0 || got.ExpiresAt != end) {
			t.Fatalf("pending poll lost Retry-After or expiresAt: %+v", got)
		}
	}
	if result, err := c.StartLogin(ctx, hostv1.StartLoginRequest{}); err != nil || result.Status != "approved" || result.Credential == nil {
		t.Fatalf("instant StartLogin: %+v, %v", result, err)
	}
	if p, err := c.ListLoginSessions(ctx, hostv1.PageOptions{Limit: 4}); err != nil || len(p.Items) != 1 || p.Items[0].ID != "session-1" {
		t.Fatalf("ListLoginSessions: %+v, %v", p, err)
	}
	if err := c.RevokeLoginSession(ctx, "session-1"); err != nil {
		t.Fatal(err)
	}
}

func TestLoginVerificationURL(t *testing.T) {
	for _, base := range []string{"https://other.example", "http://host.example", origin + ":8443", "https://user@host.example", origin + "/%2e", origin + "/" + pollSecret} {
		t.Run(base, func(t *testing.T) {
			reply := strings.Replace(pending, origin+"/verify", base+"/verify", 1)
			c := scripted(t, discovery, exchange{method: "POST", path: "/api/login", public: true, status: 202, body: `{}`, reply: reply})
			if result, err := c.StartLogin(t.Context(), hostv1.StartLoginRequest{}); err == nil || result.Pending != nil {
				t.Fatalf("accepted unsafe verificationUrl: %+v, %v", result, err)
			}
		})
	}
	c := scripted(t, discovery, exchange{method: "POST", path: "/api/login", public: true, status: 202, body: `{}`,
		reply: strings.Replace(pending, origin+"/verify", origin+":443/verify", 1)})
	if got, err := c.StartLogin(t.Context(), hostv1.StartLoginRequest{}); err != nil || got.RetryAfter != 2*time.Second {
		t.Fatalf("same-origin default port and retry fallback: %+v, %v", got, err)
	}
}

const (
	settlement = `{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://docs.example/terms","reconcileLimitSeconds":600,"usageDelayLimitSeconds":60,"paymentMethods":[{"method":"` + method + `","asset":"USD","billingModel":"prepaid","minAmount":"0","maxAmount":"999999999999999999.99999999","supportsStanding":true,"maxWindowSeconds":null,"supportsTopUp":true,"refundPolicy":"full","autonomous":false,"challengeRequired":true}]}`
	offering   = `{"id":"basic","revision":"r1","form":"` + form + `","pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":8,"components":[{"id":"base","kind":"action","action":"create","price":"0.00000001"},{"id":"usage","kind":"metered","meter":"` + meter + `","unitQuantity":"1000","unitPrice":"2.500"}],"exitGraceSeconds":86400,"acceptedMethods":["` + method + `"],"termsUrl":"https://docs.example/terms"}`
	billing    = `{"principal":"org-1","periodStart":"` + ts + `","periodEnd":"` + end + `","asOf":"` + ts + `","currencies":[{"asset":"USD","estimatedSpend":"0.01","billedSpend":"0","availableBalance":"12345678901234567890.00000001","activeAllowances":1}],"latestReceipts":[{"id":"receipt-1","kind":"funding","issuedAt":"` + ts + `","asset":"USD","subtotal":"1.00","taxAmount":"0.10","total":"1.10","url":null}]}`
	nextAction = `{"kind":"redirect","url":"https://checkout.example/pay?ref=1#continue","instructions":"Continue checkout","data":{"checkout":"co-1"}}`
	usage      = `{"id":"entry-1","allowanceId":"al-1","resourceUid":"res-1","operationId":null,"offering":{"id":"basic","revision":"r1"},"kind":"metered","componentId":"usage","meter":"` + meter + `","quantity":"100000000000000001","periodStart":"` + ts + `","periodEnd":"` + end + `","asset":"USD","amount":"0.125","recordedAt":"` + end + `"}`
)

func allowance(status, cap, nextAction string) string {
	closing := "null"
	if status == "closed" {
		closing = `{"settledAt":"` + ts + `","closeReason":"client_requested","finalAmount":"0","taxAmount":"0","billedAmount":"0","refundedAmount":"0","receiptUrl":null}`
	}
	return fmt.Sprintf(`{"id":"al-1","asset":"USD","method":%q,"billingModel":"prepaid","clientReference":"ref","status":%q,"maxAmount":%q,"chargedAmount":"0","heldAmount":"0","availableAmount":%q,"billedAmount":"0","windowSeconds":null,"windowStartedAt":null,"windowExpiresAt":null,"stoppedAt":null,"nextAction":%s,"receiptUrl":null,"failureMessage":null,"settlement":%s,"createdAt":%q}`,
		method, status, cap, cap, nextAction, closing, ts)
}

func TestSettlementRoutes(t *testing.T) {
	doc := strings.TrimSuffix(discovery, "}") + `,"settlement":` + settlement + "}"
	resourceWithBilling := strings.TrimSuffix(resource, "}") + `,"settlement":{"allowanceId":"al-1","offering":{"id":"basic","revision":"r1"},"exitGraceSeconds":86400,"exitDeadline":null,"paused":false}}`
	c := scripted(t, doc,
		exchange{method: "GET", path: "/api/offerings", public: true, query: url.Values{"form": {form}, "limit": {"1"}}, status: 200, reply: page(offering, "null")},
		exchange{method: "GET", path: "/api/offerings/basic/revisions/r1", public: true, status: 200, reply: offering},
		exchange{method: "GET", path: "/api/billing/summary", status: 200, reply: billing},
		exchange{method: "POST", path: "/api/allowances", key: key, credential: "proof", status: 202, retryAfter: "4", body: `{"method":"` + method + `","asset":"USD","maxAmount":"10.00","windowSeconds":null,"clientReference":"ref"}`, reply: allowance("pending", "0", nextAction)},
		exchange{method: "GET", path: "/api/allowances", query: url.Values{"status": {"active"}, "clientReference": {"ref"}}, status: 200, reply: page(allowance("active", "10.00", "null"), "null")},
		exchange{method: "GET", path: "/api/allowances/al-1", status: 200, reply: allowance("active", "10.00", "null")},
		exchange{method: "POST", path: "/api/allowances/al-1/fund", key: key, status: 202, retryAfter: "3", body: `{"addAmount":"0.00000001"}`, reply: allowance("active", "10.00", nextAction)},
		exchange{method: "POST", path: "/api/allowances/al-1/close", key: key, status: 202, retryAfter: "2", reply: allowance("closing", "10.00", "null")},
		exchange{method: "POST", path: "/api/allowances/al-1/close", key: key, status: 200, reply: allowance("closed", "10.00", "null")},
		exchange{method: "GET", path: "/api/allowances/al-1/usage", query: url.Values{"resourceUid": {"res-1"}, "from": {ts}, "to": {end}}, status: 200, reply: page(usage, "null")},
		exchange{method: "POST", path: "/api/resources/res-1/billing", key: key, gen: "1", status: 200, body: `{"allowanceId":"al-1","offering":{"id":"basic","revision":"r1"}}`, reply: resourceWithBilling},
	)
	ctx := t.Context()
	if p, err := c.ListOfferings(ctx, form, hostv1.PageOptions{Limit: 1}); err != nil || len(p.Items) != 1 || p.Items[0].Components[1].Meter != meter {
		t.Fatalf("ListOfferings: %+v, %v", p, err)
	}
	if o, err := c.GetOfferingRevision(ctx, "basic", "r1"); err != nil || o.Components[0].Price != "0.00000001" || o.Components[1].UnitPrice != "2.500" {
		t.Fatalf("GetOfferingRevision: %+v, %v", o, err)
	}
	if s, err := c.GetBillingSummary(ctx); err != nil || len(s.Currencies) != 1 ||
		s.Currencies[0].AvailableBalance != "12345678901234567890.00000001" {
		t.Fatalf("GetBillingSummary: %+v, %v", s, err)
	}
	ref := "ref"
	if a, err := c.CreateAllowance(ctx, hostv1.CreateAllowanceRequest{
		Method: method, Asset: "USD", MaxAmount: "10.00", ClientReference: &ref, IdempotencyKey: key, PaymentCredential: "proof",
	}); err != nil || a.NextAction == nil || a.NextAction.URL != "https://checkout.example/pay?ref=1#continue" || a.RetryAfter != 4*time.Second {
		t.Fatalf("CreateAllowance: %+v, %v", a, err)
	}
	if p, err := c.ListAllowances(ctx, hostv1.AllowanceFilters{Status: "active", ClientReference: &ref}, hostv1.PageOptions{}); err != nil ||
		len(p.Items) != 1 || p.Items[0].MaxAmount != "10.00" {
		t.Fatalf("ListAllowances: %+v, %v", p, err)
	}
	if a, err := c.GetAllowance(ctx, "al-1"); err != nil || a.Status != "active" {
		t.Fatalf("GetAllowance: %+v, %v", a, err)
	}
	if a, err := c.FundAllowance(ctx, "al-1", hostv1.FundAllowanceRequest{AddAmount: "0.00000001", IdempotencyKey: key}); err != nil ||
		a.Status != "active" || a.HTTPStatus != 202 || a.RetryAfter != 3*time.Second || a.NextAction == nil {
		t.Fatalf("FundAllowance: %+v, %v", a, err)
	}
	for _, want := range []string{"closing", "closed"} {
		if a, err := c.CloseAllowance(ctx, "al-1", key); err != nil || a.Status != want || (a.Settlement != nil) != (want == "closed") {
			t.Fatalf("CloseAllowance: %+v, %v", a, err)
		}
	}
	if p, err := c.ListAllowanceUsage(ctx, "al-1", hostv1.AllowanceUsageFilters{ResourceUID: "res-1", From: ts, To: end}, hostv1.PageOptions{}); err != nil ||
		len(p.Items) != 1 || p.Items[0].Quantity == nil || *p.Items[0].Quantity != "100000000000000001" || p.Items[0].Amount != "0.125" {
		t.Fatalf("ListAllowanceUsage: %+v, %v", p, err)
	}
	id := "al-1"
	if r, err := c.UpdateResourceBilling(ctx, "res-1", hostv1.UpdateResourceBillingRequest{
		IdempotencyKey: key, ExpectedGeneration: 1, AllowanceID: &id, Offering: &hostv1.OfferingRef{ID: "basic", Revision: "r1"},
	}); err != nil || r.Generation != 2 || r.Billing == nil || r.Billing.Offering.Revision != "r1" {
		t.Fatalf("UpdateResourceBilling: %+v, %v", r, err)
	}
}

func TestPaymentProblemsAndMalformedSettlement(t *testing.T) {
	doc := strings.TrimSuffix(discovery, "}") + `,"settlement":` + settlement + "}"
	c := scripted(t, doc,
		exchange{method: "POST", path: "/api/allowances", key: key, status: 402,
			body:  `{"method":"` + method + `","asset":"USD","maxAmount":"10","windowSeconds":null}`,
			reply: problem(hostv1.ProblemPaymentRequired, 402, `,"challenge":{"amount":"10"},"paymentRequired":{"rail":"example"}`)},
		exchange{method: "POST", path: "/api/allowances/al-1/fund", key: key, status: 402,
			body: `{"addAmount":"10"}`, reply: problem(hostv1.ProblemPaymentFailed, 402, "")},
		exchange{method: "GET", path: "/api/allowances/al-1", status: 200,
			reply: allowance("active", "10", strings.Replace(nextAction, "https://checkout.example", "http://checkout.example", 1))},
		exchange{method: "GET", path: "/api/billing/summary", status: 200, reply: strings.Replace(billing, `"0.01"`, `0.01`, 1)},
		exchange{method: "GET", path: "/api/allowances/al-1/usage", status: 200,
			reply: page(strings.Replace(usage, `"operationId":null`, `"operationId":"op-1"`, 1), "null")},
	)
	ctx := t.Context()
	_, err := c.CreateAllowance(ctx, hostv1.CreateAllowanceRequest{IdempotencyKey: key, Method: method, Asset: "USD", MaxAmount: "10"})
	var p *hostv1.ProblemError
	if !hostv1.IsPaymentRequired(err) || hostv1.IsPaymentFailed(err) || !errors.As(err, &p) ||
		string(p.Extensions["challenge"]) != `{"amount":"10"}` || string(p.Extensions["paymentRequired"]) != `{"rail":"example"}` {
		t.Fatalf("payment-required: %+v, %v", p, err)
	}
	_, err = c.FundAllowance(ctx, "al-1", hostv1.FundAllowanceRequest{IdempotencyKey: key, AddAmount: "10"})
	if !hostv1.IsPaymentFailed(err) || hostv1.IsPaymentRequired(err) {
		t.Fatalf("payment-failed: %v", err)
	}
	if _, err := c.GetAllowance(ctx, "al-1"); err == nil {
		t.Fatal("accepted insecure checkout URL")
	}
	if _, err := c.GetBillingSummary(ctx); err == nil {
		t.Fatal("accepted a JSON number as a DecimalAmount")
	}
	if _, err := c.ListAllowanceUsage(ctx, "al-1", hostv1.AllowanceUsageFilters{}, hostv1.PageOptions{}); err == nil {
		t.Fatal("accepted a metered usage record with an Operation ID")
	}
}

func TestRefusesRedirects(t *testing.T) {
	for _, tc := range []struct {
		name, location string
		discovery      bool
	}{
		{"discovery", "https://other.example/api", true},
		{"same-origin", origin + "/outside-api", false},
		{"cross-origin", "https://other.example/api", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					checkExchange(t, r, exchange{method: "GET", path: hostv1.DiscoveryPath, public: true})
					if !tc.discovery {
						return resp(200, discovery), nil
					}
				} else if calls == 2 && !tc.discovery {
					checkExchange(t, r, exchange{method: "GET", path: "/api/me"})
				} else {
					t.Fatalf("followed redirect to %s", r.URL)
				}
				out := resp(307, "")
				out.Header.Set("Location", tc.location)
				return out, nil
			})
			h := &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error {
				t.Fatal("called original redirect handler")
				return nil
			}}
			c := hostv1.New(origin, token, h)
			_, err := c.Discover(t.Context())
			if !tc.discovery {
				if err != nil {
					t.Fatal(err)
				}
				_, err = c.Me(t.Context())
			}
			var p *hostv1.ProblemError
			if !errors.As(err, &p) || p.StatusCode != 307 {
				t.Fatalf("redirect error: %v", err)
			}
		})
	}
}

func TestBoundedResponseAndNoMutationRetry(t *testing.T) {
	var attempts int
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case hostv1.DiscoveryPath:
			return resp(200, discovery), nil
		case "/api/me":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(strings.Repeat("x", (8<<20)+1))), ContentLength: -1}, nil
		case "/api/resources/res-1":
			attempts++
			return nil, io.ErrUnexpectedEOF
		default:
			t.Fatalf("unexpected request: %v", r)
			return nil, nil
		}
	})
	c := hostv1.New(origin, token, &http.Client{Transport: rt})
	if _, err := c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Me(t.Context()); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("unbounded response: %v", err)
	}
	for _, tc := range []struct {
		id, key string
		gen     int64
	}{
		{"..", key, 1}, {"res%2F1", key, 1}, {"res?x=1", key, 1},
		{"res-1", "short", 1}, {"res-1", "\"" + key + "\"", 1},
		{"res-1", key, 0}, {"res-1", key, 1000000000000000},
	} {
		if _, err := c.DeleteResource(t.Context(), tc.id, hostv1.DeleteResourceRequest{IdempotencyKey: tc.key, ExpectedGeneration: tc.gen}); err == nil {
			t.Errorf("accepted invalid delete request %+v", tc)
		}
	}
	if attempts != 0 {
		t.Fatalf("invalid mutation inputs reached the transport %d times", attempts)
	}
	if _, err := c.DeleteResource(t.Context(), "res-1", hostv1.DeleteResourceRequest{IdempotencyKey: key, ExpectedGeneration: 1}); err == nil || attempts != 1 {
		t.Fatalf("transport failure got %d attempts, error %v", attempts, err)
	}
}

func TestCreateResourceOutcomeUncertain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		reply     string
		transport error
		uncertain bool
	}{
		{name: "server failure", status: 503, reply: problem(hostv1.ProblemTemporarilyUnavailable, 503, ""), uncertain: true},
		{name: "transport failure", transport: io.ErrUnexpectedEOF, uncertain: true},
		{name: "malformed success", status: 202, reply: `{}`, uncertain: false},
		{name: "client failure", status: 400, reply: problem(hostv1.ProblemInvalidRequest, 400, ""), uncertain: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == hostv1.DiscoveryPath {
					return resp(200, discovery), nil
				}
				if tc.transport != nil {
					return nil, tc.transport
				}
				out := resp(tc.status, tc.reply)
				if tc.status >= 400 {
					out.Header.Set("Content-Type", "application/problem+json")
				}
				return out, nil
			})
			c := hostv1.New(origin, token, &http.Client{Transport: rt})
			if _, err := c.Discover(t.Context()); err != nil {
				t.Fatal(err)
			}
			_, err := c.CreateResource(t.Context(), hostv1.CreateResourceRequest{
				IdempotencyKey: key, Form: form, Name: "widget", Spec: map[string]any{"size": 1},
			})
			if got := hostv1.IsCreateResourceOutcomeUncertain(err); got != tc.uncertain {
				t.Fatalf("uncertain = %t, want %t (err %v)", got, tc.uncertain, err)
			}
		})
	}
}

func TestConcurrentDiscover(t *testing.T) {
	var discoverCalls atomic.Int64
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case hostv1.DiscoveryPath:
			if r.Header.Get("Authorization") != "" {
				return nil, errors.New("discovery sent credentials")
			}
			discoverCalls.Add(1)
			return resp(200, discovery), nil
		case "/api/me":
			if r.Header.Get("Authorization") != "Bearer "+token {
				return nil, errors.New("private route lost credentials")
			}
			return resp(200, principal), nil
		default:
			return nil, errors.New("unexpected concurrent request")
		}
	})
	c := hostv1.New(origin, token, &http.Client{Transport: rt})
	ctx := t.Context()
	const readers = 24
	var wg sync.WaitGroup
	for i := range readers {
		wg.Go(func() {
			call := c.Discover
			if i%2 == 0 {
				call = func(ctx context.Context) (hostv1.Discovery, error) {
					return c.DiscoverAtRoot(ctx, root)
				}
			}
			d, err := call(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			// Returned metadata must never alias the internal snapshot.
			d.Authentication.Schemes[0] = "ignored"
			d.Extensions["ignored"] = json.RawMessage("{}")
			if p, err := c.Me(ctx); err != nil || p.Principal != "org-1" {
				t.Errorf("Me after discovery: %+v, %v", p, err)
			}
		})
	}
	wg.Wait()
	if got := discoverCalls.Load(); got != readers {
		t.Errorf("discovery requests: got %d want %d", got, readers)
	}
}

func TestDiscoveryRefreshRetainsValidatedCache(t *testing.T) {
	calls := 0
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Path {
		case hostv1.DiscoveryPath:
			if calls == 1 {
				return resp(200, discovery), nil
			}
			return resp(503, ""), nil
		case "/api/me":
			return resp(200, principal), nil
		default:
			t.Fatalf("unexpected request: %s", r.URL)
			return nil, nil
		}
	})
	c := hostv1.New(origin, token, &http.Client{Transport: rt})
	if _, err := c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Discover(t.Context()); err == nil {
		t.Fatal("expected refresh failure")
	}
	if got, err := c.Me(t.Context()); err != nil || got.Principal != "org-1" {
		t.Fatalf("validated discovery cache lost after refresh failure: %+v, %v", got, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Discover(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled discovery error: %v", err)
	}
	if calls != 3 {
		t.Fatalf("unexpected requests after canceled discovery: %d", calls)
	}
}

func TestNonCreateTransportErrorsPreserveUnderlyingCauseAndAreNotAmbiguousCreate(t *testing.T) {
	connRefused := errors.New("dial tcp 127.0.0.1:8787: connect: connection refused")
	dnsErr := errors.New("lookup host.invalid: no such host")
	tlsErr := errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority")

	for _, tc := range []struct {
		name  string
		cause error
	}{
		{name: "connection refused on Discover", cause: connRefused},
		{name: "DNS error on Discover", cause: dnsErr},
		{name: "TLS error on Discover", cause: tlsErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, tc.cause
			})
			c := hostv1.New(origin, token, &http.Client{Transport: rt})
			_, err := c.Discover(t.Context())
			if err == nil {
				t.Fatal("expected discovery transport error")
			}
			if !errors.Is(err, tc.cause) {
				t.Fatalf("error %v does not wrap underlying cause %v", err, tc.cause)
			}
			if !strings.Contains(err.Error(), tc.cause.Error()) {
				t.Fatalf("error %q lost underlying message %q", err.Error(), tc.cause.Error())
			}
			if strings.Contains(strings.ToLower(err.Error()), "ambiguous create") {
				t.Fatalf("non-create error %q must not report ambiguous create", err.Error())
			}
			if hostv1.IsCreateResourceOutcomeUncertain(err) {
				t.Fatalf("non-create error %v must not be classified as uncertain create", err)
			}
		})
	}

	t.Run("GET GetResource transport error preserves cause without ambiguous create", func(t *testing.T) {
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == hostv1.DiscoveryPath {
				return resp(200, discovery), nil
			}
			return nil, connRefused
		})
		c := hostv1.New(origin, token, &http.Client{Transport: rt})
		if _, err := c.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		_, err := c.GetResource(t.Context(), "res-1", false)
		if err == nil {
			t.Fatal("expected GET transport error")
		}
		if !errors.Is(err, connRefused) || !strings.Contains(err.Error(), connRefused.Error()) {
			t.Fatalf("GET error %v lost underlying cause %v", err, connRefused)
		}
		if strings.Contains(strings.ToLower(err.Error()), "ambiguous create") || hostv1.IsCreateResourceOutcomeUncertain(err) {
			t.Fatalf("GET error %v must not be classified as ambiguous create", err)
		}
	})

	t.Run("CreateResource transport error stays uncertain while preserving underlying cause", func(t *testing.T) {
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == hostv1.DiscoveryPath {
				return resp(200, discovery), nil
			}
			return nil, io.ErrUnexpectedEOF
		})
		c := hostv1.New(origin, token, &http.Client{Transport: rt})
		if _, err := c.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		_, err := c.CreateResource(t.Context(), hostv1.CreateResourceRequest{
			IdempotencyKey: key, Form: form, Name: "widget", Spec: map[string]any{"size": 1},
		})
		if err == nil {
			t.Fatal("expected CreateResource transport error")
		}
		if !hostv1.IsCreateResourceOutcomeUncertain(err) {
			t.Fatalf("CreateResource transport error %v must be classified as uncertain", err)
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), io.ErrUnexpectedEOF.Error()) {
			t.Fatalf("CreateResource transport error %v must preserve underlying cause %v", err, io.ErrUnexpectedEOF)
		}
		if !hostv1.IsTransportError(err) {
			t.Fatalf("CreateResource transport error %v must be classified as transport error", err)
		}
	})
}

func TestPrincipalInfoRequiresLabelAndMaxWindowPositive(t *testing.T) {
	t.Run("missing principal label rejected", func(t *testing.T) {
		c := scripted(t, discovery,
			exchange{method: "GET", path: "/api/me", status: 200, reply: `{"principal":"org-1"}`},
			exchange{method: "GET", path: "/api/me", status: 200, reply: `{"principal":"org-1","label":null}`},
		)
		if _, err := c.Me(t.Context()); err == nil {
			t.Fatal("accepted PrincipalInfo without label member")
		}
		me, err := c.Me(t.Context())
		if err != nil || me.Principal != "org-1" || me.Label != nil {
			t.Fatalf("PrincipalInfo with null label failed: %+v, %v", me, err)
		}
	})

	t.Run("zero payment method maxWindowSeconds rejected", func(t *testing.T) {
		badSettlement := strings.Replace(settlement, `"maxWindowSeconds":null`, `"maxWindowSeconds":0`, 1)
		badDoc := strings.TrimSuffix(discovery, "}") + `,"settlement":` + badSettlement + "}"
		rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return resp(200, badDoc), nil
		})
		if _, err := hostv1.New(origin, token, &http.Client{Transport: rt}).Discover(t.Context()); err == nil {
			t.Fatal("accepted payment method with maxWindowSeconds=0")
		}
	})
}

func TestDiscoverDoesNotBlockConcurrentAPICalls(t *testing.T) {
	discoverStarted := make(chan struct{})
	releaseDiscover := make(chan struct{})
	var discoverCount atomic.Int32
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case hostv1.DiscoveryPath:
			if discoverCount.Add(1) == 2 {
				close(discoverStarted)
				<-releaseDiscover
			}
			return resp(200, discovery), nil
		case "/api/me":
			return resp(200, principal), nil
		default:
			return nil, errors.New("unexpected path")
		}
	})
	c := hostv1.New(origin, token, &http.Client{Transport: rt})
	if _, err := c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Discover(t.Context())
		done <- err
	}()
	<-discoverStarted
	// Concurrent Me() must complete immediately while Discover is in flight.
	meDone := make(chan error, 1)
	go func() {
		_, err := c.Me(t.Context())
		meDone <- err
	}()
	select {
	case err := <-meDone:
		if err != nil {
			t.Fatalf("Me while Discover in flight: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseDiscover)
		t.Fatal("Discover held lock across network I/O and blocked concurrent Me()")
	}
	close(releaseDiscover)
	if err := <-done; err != nil {
		t.Fatalf("second Discover: %v", err)
	}
}

func TestTokenSourcePerRequestRotation(t *testing.T) {
	var current atomic.Value
	current.Store("token-v1")
	var tokenCalls atomic.Int32
	var seenAuth []string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case hostv1.DiscoveryPath:
			if r.Header.Get("Authorization") != "" {
				t.Error("public discovery sent Authorization")
			}
			return resp(200, discovery), nil
		case "/api/me":
			seenAuth = append(seenAuth, r.Header.Get("Authorization"))
			return resp(200, principal), nil
		default:
			return nil, errors.New("unexpected path")
		}
	})
	c := hostv1.New(origin, "", &http.Client{Transport: rt}, hostv1.Options{
		TokenSource: func() (string, error) {
			tokenCalls.Add(1)
			v := current.Load().(string)
			if v == "fail" {
				return "", errors.New("token unavailable")
			}
			return v, nil
		},
	})
	if _, err := c.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if tokenCalls.Load() != 0 {
		t.Fatalf("Discover called TokenSource %d times, want 0", tokenCalls.Load())
	}
	if _, err := c.Me(t.Context()); err != nil {
		t.Fatal(err)
	}
	current.Store("token-v2")
	if _, err := c.Me(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seenAuth, []string{"Bearer token-v1", "Bearer token-v2"}) {
		t.Fatalf("seen Authorization headers = %v", seenAuth)
	}
	current.Store("fail")
	if _, err := c.Me(t.Context()); err == nil {
		t.Fatal("TokenSource error did not fail closed")
	}
}

func TestBoundedRetryAfterOnGETAndIdempotent429Mutation(t *testing.T) {
	t.Run("GET retries 429 and 503 with Retry-After", func(t *testing.T) {
		var attempts int
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == hostv1.DiscoveryPath {
				return resp(200, discovery), nil
			}
			attempts++
			if attempts == 1 {
				out := resp(429, problem(hostv1.ProblemRateLimited, 429, ""))
				out.Header.Set("Content-Type", "application/problem+json")
				out.Header.Set("Retry-After", "0")
				return out, nil
			}
			if attempts == 2 {
				out := resp(503, problem(hostv1.ProblemTemporarilyUnavailable, 503, ""))
				out.Header.Set("Content-Type", "application/problem+json")
				out.Header.Set("Retry-After", "0")
				return out, nil
			}
			return resp(200, principal), nil
		})
		c := hostv1.New(origin, token, &http.Client{Transport: rt}, hostv1.Options{MaxRetries: 3})
		if _, err := c.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		me, err := c.Me(t.Context())
		if err != nil || me.Principal != "org-1" || attempts != 3 {
			t.Fatalf("GET retry result: me=%+v err=%v attempts=%d", me, err, attempts)
		}
	})

	t.Run("mutation retries 429 reusing exact Idempotency-Key but does not retry 503", func(t *testing.T) {
		var keys []string
		var postAttempts int
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == hostv1.DiscoveryPath {
				return resp(200, discovery), nil
			}
			postAttempts++
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			if postAttempts == 1 {
				out := resp(429, problem(hostv1.ProblemRateLimited, 429, ""))
				out.Header.Set("Content-Type", "application/problem+json")
				out.Header.Set("Retry-After", "0")
				return out, nil
			}
			return resp(202, operation("create", 1, "pending", false, "none", "")), nil
		})
		c := hostv1.New(origin, token, &http.Client{Transport: rt}, hostv1.Options{MaxRetries: 2})
		if _, err := c.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		op, err := c.CreateResource(t.Context(), hostv1.CreateResourceRequest{
			IdempotencyKey: key, Form: form, Name: "widget", Spec: map[string]any{"size": 1},
		})
		if err != nil || op.ID != "op-1" || postAttempts != 2 {
			t.Fatalf("429 create retry: op=%+v err=%v attempts=%d", op, err, postAttempts)
		}
		if len(keys) != 2 || keys[0] != key || keys[1] != key {
			t.Fatalf("429 retry keys = %v, want exact reuse of %q", keys, key)
		}

		// 503 on mutation must NOT be retried inside hostv1.Client.
		var delAttempts int
		rt503 := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == hostv1.DiscoveryPath {
				return resp(200, discovery), nil
			}
			delAttempts++
			out := resp(503, problem(hostv1.ProblemTemporarilyUnavailable, 503, ""))
			out.Header.Set("Content-Type", "application/problem+json")
			out.Header.Set("Retry-After", "0")
			return out, nil
		})
		c503 := hostv1.New(origin, token, &http.Client{Transport: rt503}, hostv1.Options{MaxRetries: 3})
		if _, err := c503.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := c503.DeleteResource(t.Context(), "res-1", hostv1.DeleteResourceRequest{IdempotencyKey: key, ExpectedGeneration: 1}); !hostv1.IsTemporarilyUnavailable(err) || delAttempts != 1 {
			t.Fatalf("503 delete must not retry: err=%v attempts=%d", err, delAttempts)
		}
	})

	t.Run("excessive Retry-After does not wait or retry", func(t *testing.T) {
		var attempts int
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == hostv1.DiscoveryPath {
				return resp(200, discovery), nil
			}
			attempts++
			out := resp(429, problem(hostv1.ProblemRateLimited, 429, ""))
			out.Header.Set("Content-Type", "application/problem+json")
			out.Header.Set("Retry-After", "120")
			return out, nil
		})
		c := hostv1.New(origin, token, &http.Client{Transport: rt}, hostv1.Options{MaxRetries: 3, MaxRetryAfter: 5 * time.Second})
		if _, err := c.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Me(t.Context()); !hostv1.IsRateLimited(err) || attempts != 1 {
			t.Fatalf("excessive Retry-After should stop immediately: err=%v attempts=%d", err, attempts)
		}
	})
}
