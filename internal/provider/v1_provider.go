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

type v1ProviderData struct {
	client                *hostv1.Client
	discovery             hostv1.Discovery
	settlementAllowanceID string
	runtimeInputNonce     string
	runtimeInputs         map[string]string

	offeringMu      sync.RWMutex
	offeringCache   map[v1OfferingRevisionKey]*hostv1.Offering
	offeringFlights map[v1OfferingRevisionKey]*v1OfferingFlight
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
		Description: "Takoform Host API v1 Provider for exact published Forms.",
		Attributes: map[string]schema.Attribute{
			"endpoint":                schema.StringAttribute{Optional: true, Description: "Exact Host origin. May also be set via " + envEndpoint + "."},
			"host_api_root":           schema.StringAttribute{Optional: true, Description: "Optional exact Host API base URL; when set it must equal the v1 discovery BaseURL."},
			"token":                   schema.StringAttribute{Optional: true, Sensitive: true, Description: "Bearer token. May also be set via " + envToken + "; mutually exclusive with token_file and " + envTokenFile + "."},
			"token_file":              schema.StringAttribute{Optional: true, Description: "Path to a private bearer-token file. May also be set via " + envTokenFile + "; mutually exclusive with token and " + envToken + "."},
			"settlement_allowance_id": schema.StringAttribute{Optional: true, Description: "Default settlement allowance ID. May also be set via " + envV1SettlementAllowanceID + "."},
			"runtime_input_nonce":     schema.StringAttribute{Optional: true, Description: "Execution-owner supplied nonce for ephemeral runtime inputs."},
			"runtime_inputs":          schema.MapAttribute{Optional: true, Sensitive: true, ElementType: types.StringType, Description: "Ephemeral runtime input values; never written to resource state."},
			"allow_insecure_loopback": schema.BoolAttribute{Optional: true, Description: "Allow plain HTTP only for explicit IPv4 or IPv6 loopback endpoints."},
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
	if tokenFile != "" {
		var err error
		token, err = readBearerTokenFile(tokenFile)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("token_file"), "Invalid token file", "The configured bearer-token file is unavailable or insecure.")
			return
		}
	}
	if token != "" && !v1BearerTokenPattern.MatchString(token) {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Invalid bearer token", "Use a valid Takoform bearer credential.")
		return
	}

	runtimeInputs := map[string]string{}
	if !cfg.RuntimeInputs.IsNull() && !cfg.RuntimeInputs.IsUnknown() {
		resp.Diagnostics.Append(cfg.RuntimeInputs.ElementsAs(ctx, &runtimeInputs, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	nonce := cfg.RuntimeInputNonce.ValueString()
	if nonce != "" || len(runtimeInputs) > 0 {
		if err := validateV1RuntimeInputNonce(nonce); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("runtime_input_nonce"), "Invalid runtime_input_nonce", err.Error())
			return
		}
		if err := validateV3RuntimeInputProviderConfiguration(nonce, runtimeInputs); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("runtime_inputs"), "Invalid runtime input configuration", err.Error())
			return
		}
	}

	client := hostv1.New(endpoint, token, p.httpClient, hostv1.Options{AllowInsecureLoopback: allowLoopback})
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
		offeringCache: make(map[v1OfferingRevisionKey]*hostv1.Offering),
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
