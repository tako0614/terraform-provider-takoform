package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
)

const v2SchemaVersion int64 = 2

var v2IDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type v2FormDef struct {
	typeName, form string
	spec           map[string]schema.Attribute
}

func v2String(required bool) schema.StringAttribute {
	return schema.StringAttribute{Required: required, Optional: !required}
}
func v2Int(required bool) schema.Int64Attribute {
	return schema.Int64Attribute{Required: required, Optional: !required}
}
func v2Bool(required bool) schema.BoolAttribute {
	return schema.BoolAttribute{Required: required, Optional: !required}
}
func v2Ref() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Required: true, Attributes: map[string]schema.Attribute{"resource_uid": v2String(true)}}
}
func v2OptionalRef() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{"resource_uid": v2String(true)}}
}
func v2Artifact() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required:      true,
		Attributes:    map[string]schema.Attribute{"url": v2String(true), "sha256": v2String(true)},
		PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()},
	}
}
func v2JSONString() schema.StringAttribute {
	return schema.StringAttribute{Optional: true, Computed: true, CustomType: v2JSONSemanticStringType{}, Default: stringdefault.StaticString("{}")}
}
func v2SetString(required bool, defaultEmpty bool) schema.SetAttribute {
	attribute := schema.SetAttribute{Required: required, Optional: !required, Computed: defaultEmpty && !required, ElementType: schema.StringAttribute{}.GetType()}
	if defaultEmpty {
		attribute.Default = v2EmptySetDefault(attribute)
	}
	return attribute
}
func v2Binding() schema.SetNestedAttribute {
	attribute := schema.SetNestedAttribute{Optional: true, Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{"name": v2String(true), "resource": v2Ref()}}}
	attribute.Default = v2EmptySetDefault(attribute)
	return attribute
}
func v2EmptySetDefault(attribute schema.Attribute) defaults.Set {
	setType, ok := attribute.GetType().(basetypes.SetType)
	if !ok {
		panic("v2 empty collection default requires a set attribute")
	}
	return setdefault.StaticValue(types.SetValueMust(setType.ElemType, []attr.Value{}))
}

var v2Forms = []v2FormDef{
	{"takoform_module_worker", edgev2.ModuleWorkerURL, nil},
	{"takoform_container", edgev2.ContainerURL, map[string]schema.Attribute{
		"image": v2String(true), "http_port": v2Int(true), "health_path": v2String(true), "workload_revision": v2String(true),
		"environment": schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType,
			Default: mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
		},
		"required_sensitive_vars": v2SetString(false, true),
		"outbound_internet":       schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
	}},
	{"takoform_worker_bundle", edgev2.WorkerBundleURL, map[string]schema.Attribute{"artifact": v2Artifact()}},
	{"takoform_static_asset_bundle", edgev2.StaticAssetBundleURL, map[string]schema.Attribute{"artifact": v2Artifact()}},
	{"takoform_worker_version", edgev2.WorkerVersionURL, map[string]schema.Attribute{
		"worker": v2Ref(), "bundle": v2OptionalRef(),
		"handlers":                v2SetString(true, false),
		"vars_json":               v2JSONString(),
		"required_sensitive_vars": v2SetString(false, true),
		"kv_bindings":             v2Binding(), "sqlite_bindings": v2Binding(), "bucket_bindings": v2Binding(),
		"queue_producer_bindings": v2Binding(), "service_bindings": v2Binding(), "actor_bindings": v2Binding(), "workflow_bindings": v2Binding(),
		"assets": schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{
			"bundle": v2Ref(), "run_worker_first": v2Bool(true), "not_found_handling": v2String(true),
		}},
	}},
	{"takoform_worker_deployment", edgev2.WorkerDeploymentURL, map[string]schema.Attribute{
		"worker": v2Ref(), "versions": schema.SetNestedAttribute{Required: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"worker_version": v2Ref(), "weight": v2Int(true),
		}}},
	}},
	{"takoform_worker_endpoint", edgev2.WorkerEndpointURL, map[string]schema.Attribute{"worker": v2Ref()}},
	{"takoform_worker_custom_domain", edgev2.WorkerCustomDomainURL, map[string]schema.Attribute{
		"hostname": v2CustomDomainHostname(),
		"worker": schema.SingleNestedAttribute{Required: true, Attributes: map[string]schema.Attribute{
			"resource_uid": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		}},
	}},
	{"takoform_worker_cron_trigger", edgev2.WorkerCronTriggerURL, map[string]schema.Attribute{"worker": v2Ref(), "cron": v2String(true)}},
	{"takoform_actor_namespace", edgev2.ActorNamespaceURL, map[string]schema.Attribute{"worker": v2Ref(), "class_name": v2String(true)}},
	{"takoform_durable_workflow", edgev2.DurableWorkflowURL, map[string]schema.Attribute{"worker": v2Ref(), "class_name": v2String(true)}},
	{"takoform_edge_kv_namespace", edgev2.EdgeKVNamespaceURL, nil},
	{"takoform_edge_object_bucket", edgev2.ObjectBucketURL, nil},
	{"takoform_sqlite_database", edgev2.SQLiteDatabaseURL, nil},
	{"takoform_sqlite_migration_set", edgev2.SQLiteMigrationSetURL, map[string]schema.Attribute{"artifact": v2Artifact()}},
	{"takoform_sqlite_migration_application", edgev2.SQLiteMigrationApplicationURL, map[string]schema.Attribute{"database": v2Ref(), "migration_set": v2Ref()}},
	{"takoform_at_least_once_queue", edgev2.AtLeastOnceQueueURL, map[string]schema.Attribute{"delivery_delay_seconds": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0)}, "message_retention_seconds": v2Int(true)}},
	{"takoform_queue_consumer", edgev2.QueueConsumerURL, map[string]schema.Attribute{
		"queue": v2Ref(), "worker": v2Ref(), "max_batch_size": v2Int(true), "max_batch_timeout_seconds": v2Int(true),
		"max_concurrency": v2Int(true), "max_retries": v2Int(true), "retry_delay_seconds": v2Int(true), "dead_letter_queue": v2OptionalRef(),
	}},
}

func newV2Resources() []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(v2Forms))
	for _, def := range v2Forms {
		def := def
		out = append(out, func() resource.Resource { return &v2Resource{def: def} })
	}
	return out
}

func (r *v2Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	spaceModifiers := []planmodifier.String{stringplanmodifier.RequiresReplace(), stringplanmodifier.UseStateForUnknown()}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		// Resolve the prior default before comparing Space on an edit.
		spaceModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}
	}
	attrs := map[string]schema.Attribute{
		"name":              schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		"space":             schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: spaceModifiers},
		"uid":               schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"form_url":          schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"host_api_root":     schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"store_id":          schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"generation":        schema.Int64Attribute{Computed: true},
		"intent_id":         schema.StringAttribute{Computed: true},
		"operation_id":      schema.StringAttribute{Computed: true},
		"phase":             schema.StringAttribute{Computed: true},
		"offering_id":       schema.StringAttribute{Optional: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
		"offering_revision": schema.StringAttribute{Optional: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
	}
	if r.def.form == edgev2.WorkerEndpointURL {
		attrs["url"] = schema.StringAttribute{Computed: true, Description: "Canonical HTTPS address assigned by the Host to this WorkerEndpoint UID."}
	}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		attrs["hostname"] = schema.StringAttribute{Computed: true, Description: "Canonical custom hostname confirmed by the Host for this exact Attachment UID."}
		attrs["url"] = schema.StringAttribute{Computed: true, Description: "Canonical HTTPS address confirmed by the Host for this exact Attachment UID."}
	}
	if r.def.spec != nil {
		attrs["spec"] = schema.SingleNestedAttribute{Required: true, Attributes: r.def.spec, Description: "Typed public desired input of this exact Form; private values are not allowed."}
	}
	resp.Schema = schema.Schema{Version: v2SchemaVersion, Description: "Exact Host API v2 Form " + r.def.form, Attributes: attrs}
}
