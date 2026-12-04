// Package edgev1 projects the publisher's Edge Forms and Meters for takoform.com/v1.
package edgev1

import (
	"slices"
	"strings"
)

const (
	formBase  = "https://edge.forms.takoform.com/forms/"
	formV1    = "/1.0.0/"
	meterBase = "https://edge.forms.takoform.com/meters/"
	meterV1   = "/1.0.0"

	ModuleWorkerURL               = formBase + "ModuleWorker" + formV1
	WorkerBundleURL               = formBase + "WorkerBundle" + formV1
	WorkerVersionURL              = formBase + "WorkerVersion" + formV1
	WorkerDeploymentURL           = formBase + "WorkerDeployment" + formV1
	WorkerEndpointURL             = formBase + "WorkerEndpoint" + formV1
	WorkerCronTriggerURL          = formBase + "WorkerCronTrigger" + formV1
	EdgeKVNamespaceURL            = formBase + "EdgeKVNamespace" + formV1
	ObjectBucketURL               = formBase + "ObjectBucket" + formV1
	SQLiteDatabaseURL             = formBase + "SQLiteDatabase" + formV1
	SQLiteMigrationSetURL         = formBase + "SQLiteMigrationSet" + formV1
	SQLiteMigrationApplicationURL = formBase + "SQLiteMigrationApplication" + formV1
	AtLeastOnceQueueURL           = formBase + "AtLeastOnceQueue" + formV1
	QueueConsumerURL              = formBase + "QueueConsumer" + formV1
	ActorNamespaceURL             = formBase + "ActorNamespace" + formV1
	DurableWorkflowURL            = formBase + "DurableWorkflow" + formV1
	StaticAssetBundleURL          = formBase + "StaticAssetBundle" + formV1
	WorkerCustomDomainURL         = formBase + "WorkerCustomDomain" + formV1
	ContainerURL                  = formBase + "Container" + formV1

	WorkerRequestsMeterURL                   = meterBase + "worker-requests" + meterV1
	WorkerCPUMSMeterURL                      = meterBase + "worker-cpu-ms" + meterV1
	EgressBytesMeterURL                      = meterBase + "egress-bytes" + meterV1
	KVReadsMeterURL                          = meterBase + "kv-reads" + meterV1
	KVWritesMeterURL                         = meterBase + "kv-writes" + meterV1
	KVDeletesMeterURL                        = meterBase + "kv-deletes" + meterV1
	KVListsMeterURL                          = meterBase + "kv-lists" + meterV1
	KVStorageByteSecondsMeterURL             = meterBase + "kv-storage-byte-seconds" + meterV1
	BucketClassAOpsMeterURL                  = meterBase + "bucket-class-a-ops" + meterV1
	BucketClassBOpsMeterURL                  = meterBase + "bucket-class-b-ops" + meterV1
	BucketStorageByteSecondsMeterURL         = meterBase + "bucket-storage-byte-seconds" + meterV1
	SQLiteRowsReadMeterURL                   = meterBase + "sqlite-rows-read" + meterV1
	SQLiteRowsWrittenMeterURL                = meterBase + "sqlite-rows-written" + meterV1
	SQLiteStorageByteSecondsMeterURL         = meterBase + "sqlite-storage-byte-seconds" + meterV1
	QueueOperationsMeterURL                  = meterBase + "queue-operations" + meterV1
	ActorRequestsMeterURL                    = meterBase + "actor-requests" + meterV1
	ActorDurationMSMeterURL                  = meterBase + "actor-duration-ms" + meterV1
	ActorStorageByteSecondsMeterURL          = meterBase + "actor-storage-byte-seconds" + meterV1
	WorkflowStepsMeterURL                    = meterBase + "workflow-steps" + meterV1
	ContainerVCPUMSMeterURL                  = meterBase + "container-vcpu-ms" + meterV1
	ContainerMemoryMiBSecondsMeterURL        = meterBase + "container-memory-mib-seconds" + meterV1
	ContainerEgressBytesMeterURL             = meterBase + "container-egress-bytes" + meterV1
	ContainerImageStorageByteSecondsMeterURL = meterBase + "container-image-storage-byte-seconds" + meterV1
)

var forms = [...]struct{ kind, url, terraformType string }{
	{"ActorNamespace", ActorNamespaceURL, "takoform_actor_namespace"},
	{"AtLeastOnceQueue", AtLeastOnceQueueURL, "takoform_at_least_once_queue"},
	{"Container", ContainerURL, "takoform_container"},
	{"DurableWorkflow", DurableWorkflowURL, "takoform_durable_workflow"},
	{"EdgeKVNamespace", EdgeKVNamespaceURL, "takoform_edge_kv_namespace"},
	{"ModuleWorker", ModuleWorkerURL, "takoform_module_worker"},
	{"ObjectBucket", ObjectBucketURL, "takoform_edge_object_bucket"},
	{"QueueConsumer", QueueConsumerURL, "takoform_queue_consumer"},
	{"SQLiteDatabase", SQLiteDatabaseURL, "takoform_sqlite_database"},
	{"SQLiteMigrationApplication", SQLiteMigrationApplicationURL, "takoform_sqlite_migration_application"},
	{"SQLiteMigrationSet", SQLiteMigrationSetURL, "takoform_sqlite_migration_set"},
	{"StaticAssetBundle", StaticAssetBundleURL, "takoform_static_asset_bundle"},
	{"WorkerBundle", WorkerBundleURL, "takoform_worker_bundle"},
	{"WorkerCronTrigger", WorkerCronTriggerURL, "takoform_worker_cron_trigger"},
	{"WorkerCustomDomain", WorkerCustomDomainURL, "takoform_worker_custom_domain"},
	{"WorkerDeployment", WorkerDeploymentURL, "takoform_worker_deployment"},
	{"WorkerEndpoint", WorkerEndpointURL, "takoform_worker_endpoint"},
	{"WorkerVersion", WorkerVersionURL, "takoform_worker_version"},
}

var meters = [...]string{
	WorkerRequestsMeterURL, WorkerCPUMSMeterURL, EgressBytesMeterURL,
	KVReadsMeterURL, KVWritesMeterURL, KVDeletesMeterURL, KVListsMeterURL, KVStorageByteSecondsMeterURL,
	BucketClassAOpsMeterURL, BucketClassBOpsMeterURL, BucketStorageByteSecondsMeterURL,
	SQLiteRowsReadMeterURL, SQLiteRowsWrittenMeterURL, SQLiteStorageByteSecondsMeterURL,
	QueueOperationsMeterURL, ActorRequestsMeterURL, ActorDurationMSMeterURL, ActorStorageByteSecondsMeterURL,
	WorkflowStepsMeterURL, ContainerVCPUMSMeterURL, ContainerMemoryMiBSecondsMeterURL,
	ContainerEgressBytesMeterURL, ContainerImageStorageByteSecondsMeterURL,
}

// URLs returns the exact Edge Form URLs in catalog order.
func URLs() []string {
	out := make([]string, 0, len(forms))
	for _, form := range forms {
		out = append(out, form.url)
	}
	return out
}

// URLForKind returns the exact Edge Form URL for a case-sensitive kind.
func URLForKind(kind string) (string, bool) {
	for _, form := range forms {
		if form.kind == kind {
			return form.url, true
		}
	}
	return "", false
}

// KindForURL returns the Edge Form kind for an exact URL in the catalog.
func KindForURL(formURL string) (string, bool) {
	for _, form := range forms {
		if form.url == formURL {
			return form.kind, true
		}
	}
	return "", false
}

// TerraformTypeName returns the Terraform resource type for an exact Edge Form URL.
func TerraformTypeName(formURL string) (string, bool) {
	for _, form := range forms {
		if form.url == formURL {
			return form.terraformType, true
		}
	}
	return "", false
}

// MeterURLs returns the exact Edge Meter URLs in catalog order.
func MeterURLs() []string {
	return slices.Clone(meters[:])
}

// MeterSlugForURL returns the slug of an exact Edge Meter URL. The catalog's
// Meter identities omit the trailing slash.
func MeterSlugForURL(url string) (string, bool) {
	if !slices.Contains(meters[:], url) {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(url, meterBase), meterV1), true
}
