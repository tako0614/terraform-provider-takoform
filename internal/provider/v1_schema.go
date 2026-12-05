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
	typeName string
	form     string
	spec     map[string]schema.Attribute
}

func v1String(required bool) schema.StringAttribute {
	return schema.StringAttribute{Required: required, Optional: !required}
}

func v1Int(required bool) schema.Int64Attribute {
	return schema.Int64Attribute{Required: required, Optional: !required}
}

func v1Bool(required bool) schema.BoolAttribute {
	return schema.BoolAttribute{Required: required, Optional: !required}
}

func v1Ref() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Required: true, Attributes: map[string]schema.Attribute{"resource_uid": v1String(true)}}
}

func v1OptionalRef() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{"resource_uid": v1String(true)}}
}

func v1Artifact() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Required: true, Attributes: map[string]schema.Attribute{"url": v1String(true), "sha256": v1String(true)}}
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

func v1JSON() schema.StringAttribute {
	return schema.StringAttribute{
		CustomType:    v2JSONSemanticStringType{},
		Optional:      true,
		Computed:      true,
		Default:       stringdefault.StaticString("{}"),
		PlanModifiers: []planmodifier.String{v1JSONSemanticPlanModifier{}},
	}
}

func v1Hostname() schema.StringAttribute {
	return schema.StringAttribute{
		CustomType:    v1HostnameSemanticStringType{},
		Required:      true,
		PlanModifiers: []planmodifier.String{v1HostnameSemanticPlanModifier{}},
	}
}

func v1Set(required bool, defaultEmpty bool) schema.SetAttribute {
	attribute := schema.SetAttribute{Required: required, Optional: !required, Computed: defaultEmpty && !required, ElementType: types.StringType}
	if defaultEmpty {
		attribute.Default = v1EmptySetDefault(attribute)
	}
	return attribute
}

func v1Binding() schema.SetNestedAttribute {
	attribute := schema.SetNestedAttribute{Optional: true, Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{"name": v1String(true), "resource": v1Ref()}}}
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
	{typeName: "takoform_actor_namespace", form: edgev1.ActorNamespaceURL, spec: map[string]schema.Attribute{"worker": v1Ref(), "class_name": v1String(true)}},
	{typeName: "takoform_at_least_once_queue", form: edgev1.AtLeastOnceQueueURL, spec: map[string]schema.Attribute{
		"delivery_delay_seconds": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0)}, "message_retention_seconds": v1Int(true),
	}},
	{typeName: "takoform_container", form: edgev1.ContainerURL, spec: map[string]schema.Attribute{
		"image": v1String(true), "http_port": v1Int(true), "health_path": v1String(true), "workload_revision": v1String(true),
		"environment":             schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType, Default: mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{}))},
		"required_sensitive_vars": v1Set(false, true), "outbound_internet": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
	}},
	{typeName: "takoform_durable_workflow", form: edgev1.DurableWorkflowURL, spec: map[string]schema.Attribute{"worker": v1Ref(), "class_name": v1String(true)}},
	{typeName: "takoform_edge_kv_namespace", form: edgev1.EdgeKVNamespaceURL},
	{typeName: "takoform_module_worker", form: edgev1.ModuleWorkerURL},
	{typeName: "takoform_edge_object_bucket", form: edgev1.ObjectBucketURL},
	{typeName: "takoform_queue_consumer", form: edgev1.QueueConsumerURL, spec: map[string]schema.Attribute{
		"queue": v1Ref(), "worker": v1Ref(), "max_batch_size": v1Int(true), "max_batch_timeout_seconds": v1Int(true),
		"max_concurrency": v1Int(true), "max_retries": v1Int(true), "retry_delay_seconds": v1Int(true), "dead_letter_queue": v1OptionalRef(),
	}},
	{typeName: "takoform_sqlite_database", form: edgev1.SQLiteDatabaseURL},
	{typeName: "takoform_sqlite_migration_application", form: edgev1.SQLiteMigrationApplicationURL, spec: map[string]schema.Attribute{"database": v1Ref(), "migration_set": v1Ref()}},
	{typeName: "takoform_sqlite_migration_set", form: edgev1.SQLiteMigrationSetURL, spec: map[string]schema.Attribute{"artifact": v1Artifact()}},
	{typeName: "takoform_static_asset_bundle", form: edgev1.StaticAssetBundleURL, spec: map[string]schema.Attribute{"artifact": v1Artifact()}},
	{typeName: "takoform_worker_bundle", form: edgev1.WorkerBundleURL, spec: map[string]schema.Attribute{"artifact": v1Artifact()}},
	{typeName: "takoform_worker_cron_trigger", form: edgev1.WorkerCronTriggerURL, spec: map[string]schema.Attribute{"worker": v1Ref(), "cron": v1String(true)}},
	{typeName: "takoform_worker_custom_domain", form: edgev1.WorkerCustomDomainURL, spec: map[string]schema.Attribute{"worker": v1Ref(), "hostname": v1Hostname()}},
	{typeName: "takoform_worker_deployment", form: edgev1.WorkerDeploymentURL, spec: map[string]schema.Attribute{
		"worker": v1Ref(), "versions": schema.SetNestedAttribute{Required: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{"worker_version": v1Ref(), "weight": v1Int(true)}}},
	}},
	{typeName: "takoform_worker_endpoint", form: edgev1.WorkerEndpointURL, spec: map[string]schema.Attribute{"worker": v1Ref()}},
	{typeName: "takoform_worker_version", form: edgev1.WorkerVersionURL, spec: map[string]schema.Attribute{
		"worker": v1Ref(), "bundle": v1OptionalRef(), "handlers": v1Set(true, false), "vars_json": v1JSON(), "required_sensitive_vars": v1Set(false, true),
		"kv_bindings": v1Binding(), "bucket_bindings": v1Binding(), "sqlite_bindings": v1Binding(), "queue_producer_bindings": v1Binding(),
		"service_bindings": v1Binding(), "actor_bindings": v1Binding(), "workflow_bindings": v1Binding(), "container_bindings": v1Binding(),
		"assets": schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{"bundle": v1Ref(), "run_worker_first": v1Bool(true), "not_found_handling": v1String(true)}},
	}},
}

func newV1Resources() []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(v1Forms))
	for _, def := range v1Forms {
		def := def
		out = append(out, func() resource.Resource { return &v1Resource{def: def} })
	}
	return out
}

func (r *v1Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"name":             schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		"client_reference": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()}},
		"offering_id":      schema.StringAttribute{Optional: true, Computed: true}, "offering_revision": schema.StringAttribute{Optional: true, Computed: true},
		"allowance_id": schema.StringAttribute{Optional: true, Computed: true}, "force_update": schema.BoolAttribute{Optional: true},
		"id":         schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"generation": schema.Int64Attribute{Computed: true}, "confirmed_generation": schema.Int64Attribute{Computed: true},
		"phase": schema.StringAttribute{Computed: true}, "observed_json": schema.StringAttribute{Computed: true}, "output_json": schema.StringAttribute{Computed: true},
		"last_operation": schema.StringAttribute{Computed: true}, "last_error_code": schema.StringAttribute{Computed: true}, "last_error_message": schema.StringAttribute{Computed: true},
	}
	if r.def.form == edgev1.WorkerEndpointURL {
		attrs["hostname"] = schema.StringAttribute{Computed: true, Description: "Canonical hostname assigned to this WorkerEndpoint Resource."}
		attrs["endpoint_url"] = schema.StringAttribute{Computed: true, Description: "Canonical HTTPS address assigned to this WorkerEndpoint Resource."}
	}
	if r.def.form == edgev1.WorkerCustomDomainURL {
		attrs["hostname"] = schema.StringAttribute{Computed: true, Description: "Canonical hostname reported by the Host for this custom domain."}
		attrs["url"] = schema.StringAttribute{Computed: true, Description: "HTTPS address reported by the Host for this custom domain."}
	}
	if r.def.spec != nil {
		attrs["spec"] = schema.SingleNestedAttribute{Required: true, Attributes: r.def.spec, Description: "Typed public desired input of this exact Form; private values are never stored here."}
	}
	if r.def.form == edgev1.WorkerVersionURL || r.def.form == edgev1.ContainerURL {
		attrs["private_input_nonce"] = schema.StringAttribute{Optional: true, Computed: true, Description: "Change this value to explicitly request resupply of private inputs; it is not sent to the Host."}
	}
	resp.Schema = schema.Schema{Version: v1SchemaVersion, Description: "Exact Edge Form v1 " + r.def.form, Attributes: attrs}
}
