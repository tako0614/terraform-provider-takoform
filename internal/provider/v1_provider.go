package provider

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

const (
	envV1SettlementAllowanceID = "TAKOFORM_ALLOWANCE_ID"

	v1DiscoveryTimeout = discoveryTimeout
)

type v1Provider struct {
	version    string
	httpClient *http.Client
}

type v1ProviderConfig struct {
	Endpoint              types.String `tfsdk:"endpoint"`
	HostAPIRoot           types.String `tfsdk:"host_api_root"`
	Token                 types.String `tfsdk:"token"`
	TokenFile             types.String `tfsdk:"token_file"`
	SettlementAllowanceID types.String `tfsdk:"settlement_allowance_id"`
	RuntimeInputNonce     types.String `tfsdk:"runtime_input_nonce"`
	RuntimeInputs         types.Map    `tfsdk:"runtime_inputs"`
	AllowInsecureLoopback types.Bool   `tfsdk:"allow_insecure_loopback"`
}

type v1OfferingRevisionKey struct {
	id       string
	revision string
}

type v1OfferingFlight struct {
	done     chan struct{}
	offering hostv1.Offering
	err      error
}

type v1FormSupportFlight struct {
	done    chan struct{}
	support hostv1.FormSupport
	err     error
}

type v1ProviderData struct {
	client                *hostv1.Client
	discovery             hostv1.Discovery
	settlementAllowanceID string
	runtimeInputNonce     string
	runtimeInputs         map[string]string

	offeringMu      sync.RWMutex
	offeringCache   map[v1OfferingRevisionKey]*hostv1.Offering
	offeringFlights map[v1OfferingRevisionKey]*v1OfferingFlight

	formSupportMu      sync.RWMutex
	formSupportCache   map[string]*hostv1.FormSupport
	formSupportFlights map[string]*v1FormSupportFlight
}

func (d *v1ProviderData) getFormSupport(ctx context.Context, formURL string) (hostv1.FormSupport, error) {
	for {
		d.formSupportMu.RLock()
		cached := d.formSupportCache[formURL]
		d.formSupportMu.RUnlock()
		if cached != nil {
			return *cached, nil
		}

		d.formSupportMu.Lock()
		if cached = d.formSupportCache[formURL]; cached != nil {
			d.formSupportMu.Unlock()
			return *cached, nil
		}
		if flight := d.formSupportFlights[formURL]; flight != nil {
			d.formSupportMu.Unlock()
			select {
			case <-flight.done:
				if flight.err == nil {
					return flight.support, nil
				}
				if ctx.Err() == nil && (errors.Is(flight.err, context.Canceled) || errors.Is(flight.err, context.DeadlineExceeded)) {
					continue
				}
				return hostv1.FormSupport{}, flight.err
			case <-ctx.Done():
				return hostv1.FormSupport{}, ctx.Err()
			}
		}
		if d.formSupportFlights == nil {
			d.formSupportFlights = make(map[string]*v1FormSupportFlight)
		}
		flight := &v1FormSupportFlight{done: make(chan struct{})}
		d.formSupportFlights[formURL] = flight
		d.formSupportMu.Unlock()

		var (
			support hostv1.FormSupport
			err     error
		)
		func() {
			completed := false
			defer func() {
				d.formSupportMu.Lock()
				delete(d.formSupportFlights, formURL)
				if completed && err == nil {
					if d.formSupportCache == nil {
						d.formSupportCache = make(map[string]*hostv1.FormSupport)
					}
					stored := support
					d.formSupportCache[formURL] = &stored
				}
				flight.support = support
				if completed {
					flight.err = err
				} else {
					flight.err = errors.New("takoform v1: form support lookup aborted unexpectedly")
				}
				close(flight.done)
				d.formSupportMu.Unlock()
			}()
			support, err = d.client.GetFormSupport(ctx, formURL)
			completed = true
		}()
		return support, err
	}
}

var _ provider.Provider = (*v1Provider)(nil)

var v1BearerTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

// NewV1 returns a factory for the v1 Host API provider.
func NewV1(version string) func() provider.Provider {
	return NewV1WithHTTPClient(version, newResourceAPIHTTPClient())
}

// NewV1WithHTTPClient returns a factory using the supplied HTTP client. The
// client is passed through hostv1.New, which copies it before configuration.
func NewV1WithHTTPClient(version string, httpClient *http.Client) func() provider.Provider {
	return func() provider.Provider { return newV1WithHTTPClient(version, httpClient) }
}

func newV1WithHTTPClient(version string, httpClient *http.Client) provider.Provider {
	if httpClient == nil {
		httpClient = newResourceAPIHTTPClient()
	}
	return &v1Provider{version: version, httpClient: httpClient}
}

func (p *v1Provider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "takoform"
	resp.Version = p.version
}

func (p *v1Provider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description:         "Takoform v1 (takoform.com/v1) Provider for all 18 exact published Edge Forms 1.0.0 and generic takoform_resource for any Takoform v1 Form.",
		MarkdownDescription: "Takoform v1 (`takoform.com/v1`) Provider for all 18 exact published Edge Forms `1.0.0` and generic `takoform_resource` for any Takoform v1 Form.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Optional:            true,
				Description:         "Exact Takoform v1 Host origin (for example https://host.example) with no path, query, fragment, or userinfo. Required via this attribute or " + envEndpoint + ".",
				MarkdownDescription: "Exact Takoform v1 Host origin (for example `https://host.example`) with no path, query, fragment, or userinfo. Required via this attribute or `" + envEndpoint + "`.",
			},
			"host_api_root": schema.StringAttribute{
				Optional:            true,
				Description:         "Optional exact Host API base URL without a trailing slash, sharing the same origin as endpoint. When set, it must match the Host discovery baseUrl.",
				MarkdownDescription: "Optional exact Host API base URL without a trailing slash, sharing the same origin as `endpoint`. When set, it must match the Host discovery `baseUrl`.",
			},
			"token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				Description:         "Static Bearer token for authenticating with the Host. May also be set via " + envToken + "; mutually exclusive with token_file and " + envTokenFile + ".",
				MarkdownDescription: "Static Bearer token for authenticating with the Host. May also be set via `" + envToken + "`; mutually exclusive with `token_file` and `" + envTokenFile + "`.",
			},
			"token_file": schema.StringAttribute{
				Optional:            true,
				Description:         "Path to a private 0600 regular file containing a Bearer token, re-read on every authenticated Host request (POSIX only). May also be set via " + envTokenFile + "; mutually exclusive with token and " + envToken + ".",
				MarkdownDescription: "Path to a private `0600` regular file containing a Bearer token, re-read on every authenticated Host request (POSIX only). May also be set via `" + envTokenFile + "`; mutually exclusive with `token` and `" + envToken + "`.",
			},
			"settlement_allowance_id": schema.StringAttribute{
				Optional:            true,
				Description:         "Optional default Settlement Allowance ID used for paid (metered or included) Offerings when a resource omits allowance_id. Never injected for free Offerings. May also be set via " + envV1SettlementAllowanceID + ".",
				MarkdownDescription: "Optional default Settlement Allowance ID used for paid (`metered` or `included`) Offerings when a resource omits `allowance_id`. Never injected for `free` Offerings. May also be set via `" + envV1SettlementAllowanceID + "`.",
			},
			"runtime_input_nonce": schema.StringAttribute{
				Optional:            true,
				Description:         "Execution-owner supplied nonce for apply-time private inputs (canonical unpadded base64url of at least 16 bytes, 22..128 characters). Required whenever runtime_inputs is configured.",
				MarkdownDescription: "Execution-owner supplied nonce for apply-time private inputs (canonical unpadded base64url of at least 16 bytes, `22..128` characters). Required whenever `runtime_inputs` is configured.",
			},
			"runtime_inputs": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				Description:         "Ephemeral secret values delivered as privateInputs during apply for typed resources declaring spec.required_sensitive_vars or takoform_resource blocks setting private_input_nonce. Never written to Terraform/OpenTofu state and redacted from diagnostics.",
				MarkdownDescription: "Ephemeral secret values delivered as `privateInputs` during apply for typed resources declaring `spec.required_sensitive_vars` or `takoform_resource` blocks setting `private_input_nonce`. Never written to Terraform/OpenTofu state and redacted from diagnostics.",
			},
			"allow_insecure_loopback": schema.BoolAttribute{
				Optional:            true,
				Description:         "When true, allows plain http:// only for explicit IPv4 or IPv6 loopback endpoints (such as http://127.0.0.1:8787). Non-loopback endpoints always require HTTPS.",
				MarkdownDescription: "When `true`, allows plain `http://` only for explicit IPv4 or IPv6 loopback endpoints (such as `http://127.0.0.1:8787`). Non-loopback endpoints always require HTTPS.",
			},
		},
	}
}

func (p *v1Provider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg v1ProviderConfig
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, value := range map[string]types.String{
		"endpoint": cfg.Endpoint, "host_api_root": cfg.HostAPIRoot, "token": cfg.Token,
		"token_file": cfg.TokenFile, "settlement_allowance_id": cfg.SettlementAllowanceID,
		"runtime_input_nonce": cfg.RuntimeInputNonce,
	} {
		if value.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown v1 provider configuration", name+" must be known during provider configuration")
		}
	}
	if cfg.AllowInsecureLoopback.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("allow_insecure_loopback"), "Unknown loopback policy", "allow_insecure_loopback must be known during provider configuration")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	endpoint := firstNonEmpty(cfg.Endpoint.ValueString(), os.Getenv(envEndpoint))
	if endpoint == "" {
		resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Missing Takoform endpoint", "Set endpoint or "+envEndpoint+".")
		return
	}
	allowLoopback := !cfg.AllowInsecureLoopback.IsNull() && cfg.AllowInsecureLoopback.ValueBool()
	if err := validateV1Endpoint(endpoint, allowLoopback); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Invalid Takoform endpoint", err.Error())
		return
	}
	root := cfg.HostAPIRoot.ValueString()
	if root != "" {
		if err := validateV1HostAPIRoot(endpoint, root, allowLoopback); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("host_api_root"), "Invalid Host API root", err.Error())
			return
		}
	}

	token := firstNonEmpty(cfg.Token.ValueString(), os.Getenv(envToken))
	tokenFile := firstNonEmpty(cfg.TokenFile.ValueString(), os.Getenv(envTokenFile))
	if token != "" && tokenFile != "" {
		resp.Diagnostics.AddAttributeError(path.Root("token_file"), "Conflicting token sources", "Configure either token or token_file, not both.")
		return
	}
	var tokenSource func() (string, error)
	if tokenFile != "" {
		var err error
		token, err = readBearerTokenFile(tokenFile)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("token_file"), "Invalid token file", "The configured bearer-token file is unavailable or insecure.")
			return
		}
		pathCopy := tokenFile
		tokenSource = func() (string, error) {
			return readBearerTokenFile(pathCopy)
		}
	}
	if token != "" && !v1BearerTokenPattern.MatchString(token) {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Invalid bearer token", "Use a valid Takoform bearer credential.")
		return
	}
	staticToken := token
	if tokenSource != nil {
		staticToken = ""
	}

	runtimeInputs := map[string]string{}
	hasRuntimeInputs := false
	if !cfg.RuntimeInputs.IsNull() && !cfg.RuntimeInputs.IsUnknown() {
		elements := cfg.RuntimeInputs.Elements()
		if len(elements) > v3RuntimeInputsMaximumBindings {
			resp.Diagnostics.AddAttributeError(path.Root("runtime_inputs"), "Invalid runtime input configuration", fmt.Sprintf("runtime_inputs count must be in 0..%d", v3RuntimeInputsMaximumBindings))
			return
		}
		for name, rawElem := range elements {
			hasRuntimeInputs = true
			if !v3SensitiveBindingNamePattern.MatchString(name) {
				resp.Diagnostics.AddAttributeError(path.Root("runtime_inputs"), "Invalid runtime input configuration", "runtime_inputs binding name is invalid")
				return
			}
			elem, ok := rawElem.(types.String)
			if !ok {
				resp.Diagnostics.AddAttributeError(path.Root("runtime_inputs"), "Invalid runtime input configuration", "runtime_inputs values must be strings")
				return
			}
			if elem.IsUnknown() {
				// Unknown elements (for example outputs of resources not yet created
				// during plan) cannot be sent during plan; apply re-configures once known.
				continue
			}
			if elem.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root("runtime_inputs"), "Invalid runtime input configuration", fmt.Sprintf("runtime_inputs value for %q must not be null", name))
				return
			}
			runtimeInputs[name] = elem.ValueString()
		}
	}
	nonce := cfg.RuntimeInputNonce.ValueString()
	if nonce != "" || hasRuntimeInputs {
		if err := validateV1RuntimeInputNonce(nonce); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("runtime_input_nonce"), "Invalid runtime_input_nonce", err.Error())
			return
		}
		if err := validateV3RuntimeInputProviderConfiguration(nonce, runtimeInputs); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("runtime_inputs"), "Invalid runtime input configuration", err.Error())
			return
		}
	}

	client := hostv1.New(endpoint, staticToken, p.httpClient, hostv1.Options{
		AllowInsecureLoopback: allowLoopback,
		TokenSource:           tokenSource,
		MaxRetries:            3,
	})
	discoveryCtx, cancel := context.WithTimeout(ctx, v1DiscoveryTimeout)
	defer cancel()
	var discovery hostv1.Discovery
	var err error
	if root == "" {
		discovery, err = client.Discover(discoveryCtx)
	} else {
		discovery, err = client.DiscoverAtRoot(discoveryCtx, root)
	}
	if err != nil {
		resp.Diagnostics.AddError("Takoform v1 discovery failed", fmt.Sprintf("The configured Host did not provide the expected v1 API: %v", err))
		return
	}
	allowanceID := firstNonEmpty(cfg.SettlementAllowanceID.ValueString(), os.Getenv(envV1SettlementAllowanceID))
	data := &v1ProviderData{
		client: client, discovery: discovery, settlementAllowanceID: allowanceID,
		runtimeInputNonce: nonce, runtimeInputs: cloneV3RuntimeInputStrings(runtimeInputs),
		offeringCache:    make(map[v1OfferingRevisionKey]*hostv1.Offering),
		formSupportCache: make(map[string]*hostv1.FormSupport),
	}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func validateV1RuntimeInputNonce(nonce string) error {
	const formatHint = "canonical unpadded base64url encoding of at least 16 bytes (22..128 characters with zero trailing unused padding bits in the last base64url character, e.g. `openssl rand -base64 16 | tr '+/' '-_' | tr -d '='`)"
	if nonce == "" {
		return errors.New("runtime_input_nonce is required when runtime_inputs is set; provide a " + formatHint)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(nonce)
	valid := v3RuntimeInputsNoncePattern.MatchString(nonce) && err == nil &&
		len(decoded) >= 16 && base64.RawURLEncoding.EncodeToString(decoded) == nonce
	clearV3RuntimeInputBytes(decoded)
	if !valid {
		return errors.New("runtime_input_nonce must be a " + formatHint)
	}
	return nil
}

func validateV1Endpoint(endpoint string, allowLoopback bool) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") || strings.Contains(endpoint, "#") {
		return fmt.Errorf("endpoint must be an exact origin")
	}
	if err := hostv1.ValidateExactURL(strings.TrimSuffix(endpoint, "/")+"/provider-check", allowLoopback); err != nil {
		return fmt.Errorf("endpoint must be a valid HTTPS origin or an opted-in HTTP loopback origin")
	}
	return nil
}

func validateV1HostAPIRoot(endpoint, root string, allowLoopback bool) error {
	if strings.HasSuffix(root, "/") || hostv1.ValidateExactURL(root+"/provider-check", allowLoopback) != nil {
		return fmt.Errorf("host_api_root must be an exact API base URL without a trailing slash")
	}
	e, _ := url.Parse(endpoint)
	r, _ := url.Parse(root)
	if e == nil || r == nil || !strings.EqualFold(e.Scheme, r.Scheme) || !strings.EqualFold(e.Host, r.Host) {
		return fmt.Errorf("host_api_root must have the same origin as endpoint")
	}
	return nil
}

func (p *v1Provider) Resources(context.Context) []func() resource.Resource { return newV1Resources() }

func (p *v1Provider) DataSources(context.Context) []func() datasource.DataSource { return nil }
