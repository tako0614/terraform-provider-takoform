package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
)

const v1SchemaVersion int64 = 1

type v1FormDef struct {
	typeName    string
	form        string
	description string
	spec        map[string]schema.Attribute
}

func v1String(required bool, description string) schema.StringAttribute {
	return schema.StringAttribute{Required: required, Optional: !required, Description: description}
}

func v1Int(required bool, description string) schema.Int64Attribute {
	return schema.Int64Attribute{Required: required, Optional: !required, Description: description}
}

func v1Bool(required bool, description string) schema.BoolAttribute {
	return schema.BoolAttribute{Required: required, Optional: !required, Description: description}
}

func v1Ref(description string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required:    true,
		Description: description,
		Attributes: map[string]schema.Attribute{
			"resource_uid": v1String(true, "Exact Host-issued Resource UID of the referenced Resource."),
		},
	}
}

func v1OptionalRef(description string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional:    true,
		Description: description,
		Attributes: map[string]schema.Attribute{
			"resource_uid": v1String(true, "Exact Host-issued Resource UID of the referenced Resource."),
		},
	}
}

func v1Artifact(description string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required:    true,
		Description: description,
		Attributes: map[string]schema.Attribute{
			"url":    v1String(true, "Public HTTPS URL of the immutable artifact without credentials, query parameters, or fragment (1..8192 characters)."),
			"sha256": v1String(true, "Expected SHA-256 digest of the artifact as 64 lowercase hexadecimal characters."),
		},
	}
}

type v1JSONSemanticPlanModifier struct{}

func (v1JSONSemanticPlanModifier) Description(context.Context) string {
	return "Preserve prior state value when planned vars_json is semantically equal JSON."
}

func (v1JSONSemanticPlanModifier) MarkdownDescription(ctx context.Context) string {
	return v1JSONSemanticPlanModifier{}.Description(ctx)
}

func (v1JSONSemanticPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	left, err := decodeV2VarsJSON(req.StateValue.ValueString())
	if err != nil {
		return
	}
	right, err := decodeV2VarsJSON(req.PlanValue.ValueString())
	if err != nil {
		return
	}
	if equalV2JSON(left, right) {
		resp.PlanValue = req.StateValue
	}
}

type v1HostnameSemanticPlanModifier struct{}

func (v1HostnameSemanticPlanModifier) Description(context.Context) string {
	return "Preserve prior state value when planned hostname canonicalizes to the same DNS name."
}

func (v1HostnameSemanticPlanModifier) MarkdownDescription(ctx context.Context) string {
	return v1HostnameSemanticPlanModifier{}.Description(ctx)
}

func (v1HostnameSemanticPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	left, leftOK := edgev1.CanonicalCustomDomainHostname(req.StateValue.ValueString())
	right, rightOK := edgev1.CanonicalCustomDomainHostname(req.PlanValue.ValueString())
	if leftOK && rightOK && left == right {
		resp.PlanValue = req.StateValue
	}
}

func v1JSON(description string) schema.StringAttribute {
	return schema.StringAttribute{
		CustomType:    v2JSONSemanticStringType{},
		Optional:      true,
		Computed:      true,
		Default:       stringdefault.StaticString("{}"),
		PlanModifiers: []planmodifier.String{v1JSONSemanticPlanModifier{}},
		Description:   description,
	}
}

func v1Hostname(description string) schema.StringAttribute {
	return schema.StringAttribute{
		CustomType:    v1HostnameSemanticStringType{},
		Required:      true,
		PlanModifiers: []planmodifier.String{v1HostnameSemanticPlanModifier{}},
		Description:   description,
	}
}

func v1Set(required bool, defaultEmpty bool, description string) schema.SetAttribute {
	attribute := schema.SetAttribute{
		Required:    required,
		Optional:    !required,
		Computed:    defaultEmpty && !required,
		ElementType: types.StringType,
		Description: description,
	}
	if defaultEmpty {
		attribute.Default = v1EmptySetDefault(attribute)
	}
	return attribute
}

func v1Binding(description, targetDescription string) schema.SetNestedAttribute {
	attribute := schema.SetNestedAttribute{
		Optional:    true,
		Computed:    true,
		Description: description,
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"name":     v1String(true, "Runtime environment binding identifier exported into the Worker env object (1..64 ASCII letters, digits, '_', or '$', starting with a letter, '_', or '$')."),
				"resource": v1Ref(targetDescription),
			},
		},
	}
	attribute.Default = v1EmptySetDefault(attribute)
	return attribute
}

func v1EmptySetDefault(attribute schema.Attribute) defaults.Set {
	setType, ok := attribute.GetType().(basetypes.SetType)
	if !ok {
		panic("v1 empty collection default requires a set attribute")
	}
	return setdefault.StaticValue(types.SetValueMust(setType.ElemType, []attr.Value{}))
}

var v1Forms = []v1FormDef{
	{typeName: "takoform_actor_namespace", form: edgev1.ActorNamespaceURL,
		description: "Manages an ActorNamespace Resource (" + edgev1.ActorNamespaceURL + ") binding a stateful actor class exported by a ModuleWorker.",
		spec: map[string]schema.Attribute{
			"worker":     v1Ref("Reference to the ModuleWorker Resource that exports the actor class. Forces replacement."),
			"class_name": v1String(true, "ECMAScript class identifier exported by the ModuleWorker (1..64 characters, non-reserved). Forces replacement."),
		}},
	{typeName: "takoform_at_least_once_queue", form: edgev1.AtLeastOnceQueueURL,
		description: "Manages an AtLeastOnceQueue Resource (" + edgev1.AtLeastOnceQueueURL + ") providing durable at-least-once message delivery.",
		spec: map[string]schema.Attribute{
			"delivery_delay_seconds": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(0),
				Description: "Default delay in seconds before newly enqueued messages become visible to consumers (0..43200, default 0). Updated in place.",
			},
			"message_retention_seconds": v1Int(true, "Retention period in seconds for undelivered messages (60..1209600). Updated in place."),
		}},
	{typeName: "takoform_container", form: edgev1.ContainerURL,
		description: "Manages a Container Resource (" + edgev1.ContainerURL + ") running an HTTP OCI container workload on a Takoform v1 Host.",
		spec: map[string]schema.Attribute{
			"image":             v1String(true, "Digest-pinned OCI image reference with an explicit registry host (for example ghcr.io/example/api@sha256:<64-hex>, 1..512 characters). Updated in place."),
			"http_port":         v1Int(true, "Container HTTP listener port (1..65535). Updated in place."),
			"health_path":       v1String(true, "Absolute HTTP health probe path starting with '/' (1..2048 characters). Updated in place."),
			"workload_revision": v1String(true, "Caller-chosen workload revision identifier (1..128 ASCII letters, digits, '.', '_', or '-'). Updated in place."),
			"environment": schema.MapAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default:     mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
				Description: "Public non-secret environment variables injected into the container (at most 64 entries; must not collide with required_sensitive_vars or reserved CLOUDFLARE_/TAKOFORM_ prefixes). Updated in place.",
			},
			"required_sensitive_vars": v1Set(false, true, "Names of secret environment variables supplied at apply time via provider runtime_inputs (uppercase ASCII identifiers, at most 64 names). Values never enter state. Updated in place."),
			"outbound_internet": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether outbound internet access is enabled for the container (default false). Updated in place.",
			},
		}},
	{typeName: "takoform_durable_workflow", form: edgev1.DurableWorkflowURL,
		description: "Manages a DurableWorkflow Resource (" + edgev1.DurableWorkflowURL + ") binding a durable workflow class exported by a ModuleWorker.",
		spec: map[string]schema.Attribute{
			"worker":     v1Ref("Reference to the ModuleWorker Resource that exports the durable workflow class. Forces replacement."),
			"class_name": v1String(true, "ECMAScript class identifier exported by the ModuleWorker (1..64 characters, non-reserved). Forces replacement."),
		}},
	{typeName: "takoform_edge_kv_namespace", form: edgev1.EdgeKVNamespaceURL,
		description: "Manages an EdgeKVNamespace Resource (" + edgev1.EdgeKVNamespaceURL + ") for globally accessible key-value storage bound to Workers."},
	{typeName: "takoform_module_worker", form: edgev1.ModuleWorkerURL,
		description: "Manages a ModuleWorker Resource (" + edgev1.ModuleWorkerURL + ") representing the stable logical identity of an ES Module Worker."},
	{typeName: "takoform_edge_object_bucket", form: edgev1.ObjectBucketURL,
		description: "Manages an ObjectBucket Resource (" + edgev1.ObjectBucketURL + ") for object storage bound to Workers."},
	{typeName: "takoform_queue_consumer", form: edgev1.QueueConsumerURL,
		description: "Manages a QueueConsumer Resource (" + edgev1.QueueConsumerURL + ") connecting an AtLeastOnceQueue to a ModuleWorker queue handler.",
		spec: map[string]schema.Attribute{
			"queue":                     v1Ref("Reference to the source AtLeastOnceQueue Resource. Forces replacement."),
			"worker":                    v1Ref("Reference to the ModuleWorker Resource handling message batches. Forces replacement."),
			"max_batch_size":            v1Int(true, "Maximum number of messages delivered per batch (1..100). Updated in place."),
			"max_batch_timeout_seconds": v1Int(true, "Maximum wait time in seconds to fill a batch before delivery (0..60). Updated in place."),
			"max_concurrency":           v1Int(true, "Maximum concurrent consumer invocations (1..250). Updated in place."),
			"max_retries":               v1Int(true, "Maximum retry attempts for failed messages before dead-lettering or dropping (0..100). Updated in place."),
			"retry_delay_seconds":       v1Int(true, "Delay in seconds before retrying a failed message (0..43200). Updated in place."),
			"dead_letter_queue":         v1OptionalRef("Optional reference to a distinct AtLeastOnceQueue Resource receiving messages that exhaust max_retries. Updated in place."),
		}},
	{typeName: "takoform_sqlite_database", form: edgev1.SQLiteDatabaseURL,
		description: "Manages a SQLiteDatabase Resource (" + edgev1.SQLiteDatabaseURL + ") for relational SQLite storage bound to Workers."},
	{typeName: "takoform_sqlite_migration_application", form: edgev1.SQLiteMigrationApplicationURL,
		description: "Manages a SQLiteMigrationApplication Resource (" + edgev1.SQLiteMigrationApplicationURL + ") applying a SQLiteMigrationSet to a SQLiteDatabase.",
		spec: map[string]schema.Attribute{
			"database":      v1Ref("Reference to the target SQLiteDatabase Resource. Forces replacement."),
			"migration_set": v1Ref("Reference to the SQLiteMigrationSet Resource to apply. Forces replacement."),
		}},
	{typeName: "takoform_sqlite_migration_set", form: edgev1.SQLiteMigrationSetURL,
		description: "Manages a SQLiteMigrationSet Resource (" + edgev1.SQLiteMigrationSetURL + ") referencing an immutable SQL migration archive.",
		spec: map[string]schema.Attribute{
			"artifact": v1Artifact("Immutable SQL migration archive artifact referenced by public HTTPS URL and SHA-256 digest. Forces replacement."),
		}},
	{typeName: "takoform_static_asset_bundle", form: edgev1.StaticAssetBundleURL,
		description: "Manages a StaticAssetBundle Resource (" + edgev1.StaticAssetBundleURL + ") referencing an immutable static web asset archive.",
		spec: map[string]schema.Attribute{
			"artifact": v1Artifact("Immutable static asset bundle archive referenced by public HTTPS URL and SHA-256 digest. Forces replacement."),
		}},
	{typeName: "takoform_worker_bundle", form: edgev1.WorkerBundleURL,
		description: "Manages a WorkerBundle Resource (" + edgev1.WorkerBundleURL + ") referencing an immutable ES module Worker code archive.",
		spec: map[string]schema.Attribute{
			"artifact": v1Artifact("Immutable ES module bundle archive referenced by public HTTPS URL and SHA-256 digest. Forces replacement."),
		}},
	{typeName: "takoform_worker_cron_trigger", form: edgev1.WorkerCronTriggerURL,
		description: "Manages a WorkerCronTrigger Resource (" + edgev1.WorkerCronTriggerURL + ") scheduling a ModuleWorker's scheduled handler.",
		spec: map[string]schema.Attribute{
			"worker": v1Ref("Reference to the target ModuleWorker Resource. Forces replacement."),
			"cron":   v1String(true, "Five-field UTC cron expression specifying the execution schedule. Updated in place."),
		}},
	{typeName: "takoform_worker_custom_domain", form: edgev1.WorkerCustomDomainURL,
		description: "Manages a WorkerCustomDomain Resource (" + edgev1.WorkerCustomDomainURL + ") routing an ASCII DNS hostname to a ModuleWorker over HTTPS.",
		spec: map[string]schema.Attribute{
			"worker":   v1Ref("Reference to the target ModuleWorker Resource. Forces replacement."),
			"hostname": v1Hostname("Multi-label ASCII DNS hostname (at most 253 characters, no IPv4 literals). Compared semantically after lowercasing and stripping an optional trailing dot. Forces replacement."),
		}},
	{typeName: "takoform_worker_deployment", form: edgev1.WorkerDeploymentURL,
		description: "Manages a WorkerDeployment Resource (" + edgev1.WorkerDeploymentURL + ") routing traffic across one or more immutable WorkerVersions.",
		spec: map[string]schema.Attribute{
			"worker": v1Ref("Reference to the target ModuleWorker Resource. Forces replacement."),
			"versions": schema.SetNestedAttribute{
				Required:    true,
				Description: "Weighted set of 1..8 WorkerVersion targets whose weights must sum to 10000. Updated in place.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"worker_version": v1Ref("Reference to a WorkerVersion Resource belonging to spec.worker."),
						"weight":         v1Int(true, "Relative traffic weight for this WorkerVersion (1..10000; all entries must sum to 10000)."),
					},
				},
			},
		}},
	{typeName: "takoform_worker_endpoint", form: edgev1.WorkerEndpointURL,
		description: "Manages a WorkerEndpoint Resource (" + edgev1.WorkerEndpointURL + ") exposing a ModuleWorker on a Host-assigned HTTPS origin.",
		spec: map[string]schema.Attribute{
			"worker": v1Ref("Reference to the target ModuleWorker Resource. Forces replacement."),
		}},
	{typeName: "takoform_worker_version", form: edgev1.WorkerVersionURL,
		description: "Manages an immutable WorkerVersion Resource (" + edgev1.WorkerVersionURL + ") combining code or static assets, handlers, bindings, and environment configuration.",
		spec: map[string]schema.Attribute{
			"worker":                  v1Ref("Reference to the owning ModuleWorker Resource. Forces replacement."),
			"bundle":                  v1OptionalRef("Optional reference to a WorkerBundle Resource containing executable ES modules. Omit only for static-only versions that declare spec.assets with empty handlers and environment. Forces replacement."),
			"handlers":                v1Set(true, false, "Set of Worker event handlers activated by this version (zero to three of: fetch, scheduled, queue). Forces replacement."),
			"vars_json":               v1JSON("Strict JSON object encoding public non-secret environment variables (default \"{}\"; compared semantically). Never place secrets here. Forces replacement."),
			"required_sensitive_vars": v1Set(false, true, "Names of secret variables supplied at apply time via provider runtime_inputs (uppercase ASCII identifiers, at most 64 names). Values never enter state. Forces replacement."),
			"kv_bindings":             v1Binding("EdgeKVNamespace bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target EdgeKVNamespace Resource."),
			"bucket_bindings":         v1Binding("ObjectBucket bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target ObjectBucket Resource."),
			"sqlite_bindings":         v1Binding("SQLiteDatabase bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target SQLiteDatabase Resource."),
			"queue_producer_bindings": v1Binding("AtLeastOnceQueue producer bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target AtLeastOnceQueue Resource."),
			"service_bindings":        v1Binding("ModuleWorker service bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target ModuleWorker Resource."),
			"actor_bindings":          v1Binding("ActorNamespace bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target ActorNamespace Resource."),
			"workflow_bindings":       v1Binding("DurableWorkflow bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target DurableWorkflow Resource."),
			"container_bindings":      v1Binding("Container bindings exposed on the Worker env object (at most 64 entries). Forces replacement.", "Reference to the target Container Resource."),
			"assets": schema.SingleNestedAttribute{
				Optional:    true,
				Description: "Optional static asset routing configuration attaching a StaticAssetBundle to this WorkerVersion. Forces replacement.",
				Attributes: map[string]schema.Attribute{
					"bundle":             v1Ref("Reference to the StaticAssetBundle Resource served by this WorkerVersion."),
					"run_worker_first":   v1Bool(true, "When true, invokes the Worker's fetch handler before attempting static asset lookup (requires fetch in spec.handlers)."),
					"not_found_handling": v1String(true, "Behavior when no static asset matches a request path: none or single_page_application."),
				},
			},
		}},
}

func newV1Resources() []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(v1Forms)+1)
	for _, def := range v1Forms {
		def := def
		out = append(out, func() resource.Resource { return &v1Resource{def: def} })
	}
	out = append(out, newV1GenericResource)
	return out
}

func (r *v1Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"name": schema.StringAttribute{
			Required:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			Description:   "Portable Takoform Resource name (1..128 ASCII letters, digits, '.', '_', or '-', starting with an ASCII letter or digit). Changing this forces replacement.",
		},
		"client_reference": schema.StringAttribute{
			Optional:      true,
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
			Description:   "Optional caller-supplied correlation identifier (UTF-8, at most 128 Unicode scalar values). Generated automatically as a UUID when omitted for create crash recovery. Changing a configured value forces replacement.",
		},
		"offering_id": schema.StringAttribute{
			Optional:    true,
			Computed:    true,
			Description: "Optional Settlement Offering ID (settlement.offering.id). Auto-selected when the Host advertises exactly one active Offering for this Form. Updated in place.",
		},
		"offering_revision": schema.StringAttribute{
			Optional:    true,
			Computed:    true,
			Description: "Optional Settlement Offering revision (settlement.offering.revision). Requires offering_id. Updated in place.",
		},
		"allowance_id": schema.StringAttribute{
			Optional:    true,
			Computed:    true,
			Description: "Optional Settlement Allowance ID (settlement.allowanceId). Defaults to provider settlement_allowance_id (TAKOFORM_ALLOWANCE_ID) for paid (metered or included) Offerings. Omit for free Offerings (the provider never injects a default Allowance for free Offerings, and Hosts reject non-null allowanceId on free Offerings). Updated in place.",
		},
		"force_update": schema.BoolAttribute{
			Optional:    true,
			Description: "When true, sends force: true on update to request Host reconciliation even without a spec change.",
		},
		"id": schema.StringAttribute{
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			Description:   "Immutable Host-issued Resource UID. Pass this value to dependent resources as resource_uid and use it for terraform/tofu import.",
		},
		"generation": schema.Int64Attribute{
			Computed:    true,
			Description: "Current desired-state generation counter on the Host, used for generation-fenced updates and deletes.",
		},
		"confirmed_generation": schema.Int64Attribute{
			Computed:    true,
			Description: "Latest Host-confirmed desired-state generation, or null if initial creation has not yet been confirmed.",
		},
		"phase": schema.StringAttribute{
			Computed:    true,
			Description: "Current Host lifecycle phase of the Resource (for example pending, idle, or error).",
		},
		"observed_json": schema.StringAttribute{
			Computed:    true,
			Description: "Strict JSON encoding of the Host's observed state object for this Resource.",
		},
		"output_json": schema.StringAttribute{
			Computed:    true,
			Description: "Strict JSON encoding of the Host's output object for this Resource.",
		},
		"last_operation": schema.StringAttribute{
			Computed:    true,
			Description: "Identifier of the most recent Host Operation executed for this Resource.",
		},
		"last_error_code": schema.StringAttribute{
			Computed:    true,
			Description: "Machine-readable error code from the Host's lastError object, or null when no error is recorded.",
		},
		"last_error_message": schema.StringAttribute{
			Computed:    true,
			Description: "Redacted human-readable error message from the Host's lastError object, or null when no error is recorded.",
		},
	}
	if r.def.form == edgev1.WorkerEndpointURL {
		attrs["hostname"] = schema.StringAttribute{Computed: true, Description: "Canonical lowercase hostname assigned by the Host to this WorkerEndpoint Resource (from output.hostname)."}
		attrs["url"] = schema.StringAttribute{Computed: true, Description: "Canonical HTTPS address (https://<hostname>/) assigned by the Host to this WorkerEndpoint Resource (from output.url)."}
	}
	if r.def.form == edgev1.WorkerCustomDomainURL {
		attrs["hostname"] = schema.StringAttribute{Computed: true, Description: "Canonical lowercase hostname reported by the Host for this WorkerCustomDomain Resource (from output.hostname)."}
		attrs["url"] = schema.StringAttribute{Computed: true, Description: "Canonical HTTPS address (https://<hostname>/) reported by the Host for this WorkerCustomDomain Resource (from output.url)."}
	}
	if r.def.spec != nil {
		attrs["spec"] = schema.SingleNestedAttribute{Required: true, Attributes: r.def.spec, Description: "Typed public desired input of this exact Form; secret values are never stored here."}
	}
	if r.def.form == edgev1.WorkerVersionURL || r.def.form == edgev1.ContainerURL {
		attrs["private_input_nonce"] = schema.StringAttribute{Optional: true, Computed: true, Description: "Execution-owner nonce matching provider runtime_input_nonce to trigger apply-time private-input delivery or rotation; never sent to the Host."}
	}
	description := r.def.description
	if description == "" {
		description = "Exact Edge Form v1 " + r.def.form
	}
	resp.Schema = schema.Schema{Version: v1SchemaVersion, Description: description, Attributes: attrs}
}
