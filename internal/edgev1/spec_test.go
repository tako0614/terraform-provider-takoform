package edgev1

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestEdgeFormCatalogIsExactAndClosed(t *testing.T) {
	t.Parallel()
	want := []struct{ kind, url, terraformType string }{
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
	wantURLs := make([]string, 0, len(want))
	for _, item := range want {
		wantURLs = append(wantURLs, item.url)
		canonicalURL := "https://edge.forms.takoform.com/forms/" + item.kind + "/1.0.0/"
		if item.url != canonicalURL {
			t.Errorf("catalog URL for %s = %q, want exact publisher URL %q", item.kind, item.url, canonicalURL)
		}
		if got, ok := URLForKind(item.kind); !ok || got != item.url {
			t.Errorf("URLForKind(%q) = (%q, %v), want (%q, true)", item.kind, got, ok, item.url)
		}
		if got, ok := KindForURL(item.url); !ok || got != item.kind {
			t.Errorf("KindForURL(%q) = (%q, %v), want (%q, true)", item.url, got, ok, item.kind)
		}
		if got, ok := TerraformTypeName(item.url); !ok || got != item.terraformType {
			t.Errorf("TerraformTypeName(%q) = (%q, %v), want (%q, true)", item.url, got, ok, item.terraformType)
		}
	}
	if got := URLs(); !reflect.DeepEqual(got, wantURLs) {
		t.Errorf("URLs() = %#v, want %#v", got, wantURLs)
	}

	for _, kind := range []string{"moduleworker", "Unknown", ""} {
		if got, ok := URLForKind(kind); ok || got != "" {
			t.Errorf("URLForKind(%q) = (%q, %v), want empty/false", kind, got, ok)
		}
	}
	for _, url := range []string{
		ModuleWorkerURL + "/",
		"https://edge.forms.takoform.com/forms/moduleworker/1.0.0/",
		"https://edge.forms.takoform.com/forms/Unknown/1.0.0/",
		"",
	} {
		if got, ok := KindForURL(url); ok || got != "" {
			t.Errorf("KindForURL(%q) = (%q, %v), want empty/false", url, got, ok)
		}
	}
	for _, url := range []string{ModuleWorkerURL + "/", "https://edge.forms.takoform.com/forms/moduleworker/1.0.0/", ""} {
		if got, ok := TerraformTypeName(url); ok || got != "" {
			t.Errorf("TerraformTypeName(%q) = (%q, %v), want empty/false", url, got, ok)
		}
	}
}

func TestEdgeMeterCatalogIsExactAndClosed(t *testing.T) {
	t.Parallel()
	want := []struct{ url, slug string }{
		{WorkerRequestsMeterURL, "worker-requests"},
		{WorkerCPUMSMeterURL, "worker-cpu-ms"},
		{EgressBytesMeterURL, "egress-bytes"},
		{KVReadsMeterURL, "kv-reads"},
		{KVWritesMeterURL, "kv-writes"},
		{KVDeletesMeterURL, "kv-deletes"},
		{KVListsMeterURL, "kv-lists"},
		{KVStorageByteSecondsMeterURL, "kv-storage-byte-seconds"},
		{BucketClassAOpsMeterURL, "bucket-class-a-ops"},
		{BucketClassBOpsMeterURL, "bucket-class-b-ops"},
		{BucketStorageByteSecondsMeterURL, "bucket-storage-byte-seconds"},
		{SQLiteRowsReadMeterURL, "sqlite-rows-read"},
		{SQLiteRowsWrittenMeterURL, "sqlite-rows-written"},
		{SQLiteStorageByteSecondsMeterURL, "sqlite-storage-byte-seconds"},
		{QueueOperationsMeterURL, "queue-operations"},
		{ActorRequestsMeterURL, "actor-requests"},
		{ActorDurationMSMeterURL, "actor-duration-ms"},
		{ActorStorageByteSecondsMeterURL, "actor-storage-byte-seconds"},
		{WorkflowStepsMeterURL, "workflow-steps"},
		{ContainerVCPUMSMeterURL, "container-vcpu-ms"},
		{ContainerMemoryMiBSecondsMeterURL, "container-memory-mib-seconds"},
		{ContainerEgressBytesMeterURL, "container-egress-bytes"},
		{ContainerImageStorageByteSecondsMeterURL, "container-image-storage-byte-seconds"},
	}
	wantURLs := make([]string, 0, len(want))
	for _, item := range want {
		wantURLs = append(wantURLs, item.url)
		canonicalURL := "https://edge.forms.takoform.com/meters/" + item.slug + "/1.0.0"
		if item.url != canonicalURL {
			t.Errorf("catalog Meter URL for %s = %q, want exact publisher URL %q", item.slug, item.url, canonicalURL)
		}
		if got, ok := MeterSlugForURL(item.url); !ok || got != item.slug {
			t.Errorf("MeterSlugForURL(%q) = (%q, %v), want (%q, true)", item.url, got, ok, item.slug)
		}
	}
	if got := MeterURLs(); !reflect.DeepEqual(got, wantURLs) {
		t.Errorf("MeterURLs() = %#v, want %#v", got, wantURLs)
	}
	for _, url := range []string{WorkerRequestsMeterURL + "/", WorkerRequestsMeterURL + "?x=1", "", "https://edge.forms.takoform.com/meters/unknown/1.0.0"} {
		if got, ok := MeterSlugForURL(url); ok || got != "" {
			t.Errorf("MeterSlugForURL(%q) = (%q, %v), want empty/false", url, got, ok)
		}
	}
}

func edgeTestRef(uid string) map[string]any { return map[string]any{"resourceUid": uid} }

func edgeTestArtifact() map[string]any {
	return map[string]any{"url": "https://artifacts.example.com/app.tgz", "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
}

func edgeTestValidSpecs() map[string]map[string]any {
	return map[string]map[string]any{
		ActorNamespaceURL:             {"worker": edgeTestRef("worker-a"), "className": "Actor"},
		AtLeastOnceQueueURL:           {"messageRetentionSeconds": 60},
		ContainerURL:                  {"image": "docker.io/acme/app@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "httpPort": 8080, "healthPath": "/", "workloadRevision": "r1"},
		DurableWorkflowURL:            {"worker": edgeTestRef("worker-a"), "className": "Workflow"},
		EdgeKVNamespaceURL:            {},
		ModuleWorkerURL:               {},
		ObjectBucketURL:               {},
		QueueConsumerURL:              {"queue": edgeTestRef("queue-a"), "worker": edgeTestRef("worker-a"), "maxBatchSize": 10, "maxBatchTimeoutSeconds": 0, "maxConcurrency": 1, "maxRetries": 3, "retryDelaySeconds": 0},
		SQLiteDatabaseURL:             {},
		SQLiteMigrationApplicationURL: {"database": edgeTestRef("db-a"), "migrationSet": edgeTestRef("migration-a")},
		SQLiteMigrationSetURL:         {"artifact": edgeTestArtifact()},
		StaticAssetBundleURL:          {"artifact": edgeTestArtifact()},
		WorkerBundleURL:               {"artifact": edgeTestArtifact()},
		WorkerCronTriggerURL:          {"worker": edgeTestRef("worker-a"), "cron": "0 0 * * *"},
		WorkerCustomDomainURL:         {"worker": edgeTestRef("worker-a"), "hostname": "api.example.com"},
		WorkerDeploymentURL:           {"worker": edgeTestRef("worker-a"), "versions": []any{map[string]any{"workerVersion": edgeTestRef("version-a"), "weight": 10000}}},
		WorkerEndpointURL:             {"worker": edgeTestRef("worker-a")},
		WorkerVersionURL:              {"worker": edgeTestRef("worker-a"), "bundle": edgeTestRef("bundle-a"), "handlers": []any{}},
	}
}

func TestNormalizeSpecAcceptsAllExactTopLevelFormsAndRejectsUnknownFields(t *testing.T) {
	t.Parallel()
	specs := edgeTestValidSpecs()
	if got, want := len(specs), 18; got != want {
		t.Fatalf("test fixture has %d forms; want %d", got, want)
	}
	for _, formURL := range URLs() {
		formURL := formURL
		t.Run(formURL, func(t *testing.T) {
			spec := specs[formURL]
			if spec == nil {
				t.Fatalf("missing valid fixture for %s", formURL)
			}
			normalized, err := NormalizeSpec(formURL, spec)
			if err != nil {
				t.Fatalf("NormalizeSpec(valid) error: %v", err)
			}
			again, err := NormalizeSpec(formURL, normalized)
			if err != nil || !reflect.DeepEqual(normalized, again) {
				t.Errorf("NormalizeSpec(normalized) = %#v, %v; want %#v", again, err, normalized)
			}
			withUnknown := make(map[string]any, len(spec)+1)
			for key, value := range spec {
				withUnknown[key] = value
			}
			withUnknown["undeclared"] = true
			if _, err := NormalizeSpec(formURL, withUnknown); err == nil {
				t.Errorf("NormalizeSpec accepted an undeclared top-level field")
			}
		})
	}
	for _, formURL := range []string{"", ModuleWorkerURL + "/", "https://edge.forms.takoform.com/forms/ModuleWorker/1.0.1/"} {
		if _, err := NormalizeSpec(formURL, map[string]any{}); err == nil {
			t.Errorf("NormalizeSpec(%q) unexpectedly accepted an unlisted exact Form URL", formURL)
		}
	}
	if _, err := NormalizeSpec(ModuleWorkerURL, nil); err == nil {
		t.Error("NormalizeSpec accepted a nil spec object")
	}
}

func TestNormalizeSpecFillsDefaultsAndCanonicalizesNestedCollections(t *testing.T) {
	t.Parallel()
	queue, err := NormalizeSpec(AtLeastOnceQueueURL, map[string]any{"messageRetentionSeconds": 600})
	if err != nil {
		t.Fatal(err)
	}
	if got := queue["deliveryDelaySeconds"]; got != 0 {
		t.Errorf("deliveryDelaySeconds default = %#v, want int(0)", got)
	}
	if _, ok := queue["deliveryDelaySeconds"].(int); !ok {
		t.Errorf("bounded default has type %T, want int", queue["deliveryDelaySeconds"])
	}

	consumer, err := NormalizeSpec(QueueConsumerURL, edgeTestValidSpecs()[QueueConsumerURL])
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]int{"maxBatchSize": 10, "maxBatchTimeoutSeconds": 0, "maxConcurrency": 1, "maxRetries": 3, "retryDelaySeconds": 0} {
		if got := consumer[field]; got != want {
			t.Errorf("%s = %#v, want %d (int)", field, got, want)
		}
		if _, ok := consumer[field].(int); !ok {
			t.Errorf("%s has type %T, want int", field, consumer[field])
		}
	}

	versionInput := map[string]any{
		"worker": edgeTestRef("worker-a"), "bundle": edgeTestRef("bundle-a"),
		"handlers": []any{"queue", "fetch"}, "vars": map[string]any{"Z": int64(7), "A": []any{true, 2}},
		"requiredSensitiveVars": []any{"Z_SECRET", "A_SECRET"},
		"kvBindings": []any{
			map[string]any{"name": "Zulu", "resource": edgeTestRef("kv-z")},
			map[string]any{"name": "Alpha", "resource": edgeTestRef("kv-a")},
		},
	}
	version, err := NormalizeSpec(WorkerVersionURL, versionInput)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := version["handlers"], []any{"fetch", "queue"}; !reflect.DeepEqual(got, want) {
		t.Errorf("handlers = %#v, want %#v", got, want)
	}
	if got, want := version["requiredSensitiveVars"], []any{"A_SECRET", "Z_SECRET"}; !reflect.DeepEqual(got, want) {
		t.Errorf("requiredSensitiveVars = %#v, want %#v", got, want)
	}
	bindings, ok := version["kvBindings"].([]any)
	if !ok {
		t.Fatalf("kvBindings has type %T, want []any", version["kvBindings"])
	}
	if got := bindings[0].(map[string]any)["name"]; got != "Alpha" {
		t.Errorf("first sorted binding name = %#v, want Alpha", got)
	}
	vars := version["vars"].(map[string]any)
	if got, ok := vars["Z"].(float64); !ok || got != 7 {
		t.Errorf("vars number = %#v (%T), want float64(7)", vars["Z"], vars["Z"])
	}
	if got := vars["A"].([]any)[1]; got != float64(2) {
		t.Errorf("nested vars number = %#v (%T), want float64(2)", got, got)
	}
	for _, field := range []string{
		"handlers", "requiredSensitiveVars", "kvBindings", "bucketBindings", "sqliteBindings",
		"queueProducerBindings", "serviceBindings", "actorBindings", "workflowBindings", "containerBindings",
	} {
		if _, ok := version[field].([]any); !ok {
			t.Errorf("normalized %s has type %T, want []any", field, version[field])
		}
	}

	deploymentInput := map[string]any{
		"worker": edgeTestRef("worker-a"),
		"versions": []any{
			map[string]any{"workerVersion": edgeTestRef("version-z"), "weight": 3000},
			map[string]any{"workerVersion": edgeTestRef("version-a"), "weight": 7000},
		},
	}
	deployment, err := NormalizeSpec(WorkerDeploymentURL, deploymentInput)
	if err != nil {
		t.Fatal(err)
	}
	versions := deployment["versions"].([]any)
	if got := versions[0].(map[string]any)["workerVersion"].(map[string]any)["resourceUid"]; got != "version-a" {
		t.Errorf("first canonical deployment version UID = %#v, want version-a", got)
	}
}

func TestNormalizeSpecRejectsMalformedNestedShapes(t *testing.T) {
	t.Parallel()
	validVersion := edgeTestValidSpecs()[WorkerVersionURL]
	tests := []struct {
		name string
		form string
		spec map[string]any
	}{
		{"reference extra key", WorkerEndpointURL, map[string]any{"worker": map[string]any{"resourceUid": "worker-a", "other": true}}},
		{"invalid reference UID", WorkerEndpointURL, map[string]any{"worker": edgeTestRef("bad uid")}},
		{"reserved class name", ActorNamespaceURL, map[string]any{"worker": edgeTestRef("worker-a"), "className": "class"}},
		{"artifact query", WorkerBundleURL, map[string]any{"artifact": map[string]any{"url": "https://artifacts.example.com/a?token=x", "sha256": edgeTestArtifact()["sha256"]}}},
		{"artifact uppercase digest", StaticAssetBundleURL, map[string]any{"artifact": map[string]any{"url": edgeTestArtifact()["url"], "sha256": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}},
		{"queue self dead-letter", QueueConsumerURL, map[string]any{"queue": edgeTestRef("queue-a"), "worker": edgeTestRef("worker-a"), "deadLetterQueue": edgeTestRef("queue-a"), "maxBatchSize": 1, "maxBatchTimeoutSeconds": 0, "maxConcurrency": 1, "maxRetries": 0, "retryDelaySeconds": 0}},
		{"worker version duplicate handler", WorkerVersionURL, mergeEdgeSpec(validVersion, map[string]any{"handlers": []any{"fetch", "fetch"}})},
		{"worker version unknown nested binding key", WorkerVersionURL, mergeEdgeSpec(validVersion, map[string]any{"kvBindings": []any{map[string]any{"name": "KV", "resource": edgeTestRef("kv-a"), "other": "x"}}})},
		{"deployment total", WorkerDeploymentURL, map[string]any{"worker": edgeTestRef("worker-a"), "versions": []any{map[string]any{"workerVersion": edgeTestRef("version-a"), "weight": 9999}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NormalizeSpec(test.form, test.spec); err == nil {
				t.Error("NormalizeSpec accepted malformed nested input")
			}
		})
	}
}

func mergeEdgeSpec(base, changes map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(changes))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range changes {
		out[key] = value
	}
	return out
}

func TestExtractReferencesPreservesDeclarationAndInputArrayOrder(t *testing.T) {
	t.Parallel()
	deployment := map[string]any{
		"worker": edgeTestRef("worker-a"),
		"versions": []any{
			map[string]any{"workerVersion": edgeTestRef("version-z"), "weight": 3000},
			map[string]any{"workerVersion": edgeTestRef("version-a"), "weight": 7000},
		},
	}
	got, err := ExtractReferences(WorkerDeploymentURL, deployment)
	if err != nil {
		t.Fatal(err)
	}
	want := []ResourceReference{
		{Path: "worker", ResourceUID: "worker-a", AllowedForms: []string{ModuleWorkerURL}, Immutable: true, MutatesTarget: true},
		{Path: "versions[0].workerVersion", ResourceUID: "version-z", AllowedForms: []string{WorkerVersionURL}},
		{Path: "versions[1].workerVersion", ResourceUID: "version-a", AllowedForms: []string{WorkerVersionURL}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("deployment references = %#v, want %#v", got, want)
	}

	version := map[string]any{
		"worker": edgeTestRef("worker-a"), "bundle": edgeTestRef("bundle-a"),
		"handlers": []any{},
		"assets":   map[string]any{"bundle": edgeTestRef("assets-a"), "runWorkerFirst": false, "notFoundHandling": "none"},
		"kvBindings": []any{
			map[string]any{"name": "Zulu", "resource": edgeTestRef("kv-z")},
			map[string]any{"name": "Alpha", "resource": edgeTestRef("kv-a")},
		},
		"bucketBindings":        []any{map[string]any{"name": "Bucket", "resource": edgeTestRef("bucket-a")}},
		"sqliteBindings":        []any{map[string]any{"name": "SQLite", "resource": edgeTestRef("sqlite-a")}},
		"queueProducerBindings": []any{map[string]any{"name": "Queue", "resource": edgeTestRef("queue-a")}},
		"serviceBindings":       []any{map[string]any{"name": "Service", "resource": edgeTestRef("service-a")}},
		"actorBindings":         []any{map[string]any{"name": "Actor", "resource": edgeTestRef("actor-a")}},
		"workflowBindings":      []any{map[string]any{"name": "Workflow", "resource": edgeTestRef("workflow-a")}},
		"containerBindings":     []any{map[string]any{"name": "Container", "resource": edgeTestRef("container-a")}},
	}
	got, err = ExtractReferences(WorkerVersionURL, version)
	if err != nil {
		t.Fatal(err)
	}
	want = []ResourceReference{
		{Path: "worker", ResourceUID: "worker-a", AllowedForms: []string{ModuleWorkerURL}, Immutable: true, MutatesTarget: true},
		{Path: "bundle", ResourceUID: "bundle-a", AllowedForms: []string{WorkerBundleURL}, Immutable: true},
		{Path: "assets.bundle", ResourceUID: "assets-a", AllowedForms: []string{StaticAssetBundleURL}, Immutable: true},
		{Path: "kvBindings[0].resource", ResourceUID: "kv-z", AllowedForms: []string{EdgeKVNamespaceURL}, Immutable: true, MutatesTarget: true},
		{Path: "kvBindings[1].resource", ResourceUID: "kv-a", AllowedForms: []string{EdgeKVNamespaceURL}, Immutable: true, MutatesTarget: true},
		{Path: "bucketBindings[0].resource", ResourceUID: "bucket-a", AllowedForms: []string{ObjectBucketURL}, Immutable: true, MutatesTarget: true},
		{Path: "sqliteBindings[0].resource", ResourceUID: "sqlite-a", AllowedForms: []string{SQLiteDatabaseURL}, Immutable: true, MutatesTarget: true},
		{Path: "queueProducerBindings[0].resource", ResourceUID: "queue-a", AllowedForms: []string{AtLeastOnceQueueURL}, Immutable: true, MutatesTarget: true},
		{Path: "serviceBindings[0].resource", ResourceUID: "service-a", AllowedForms: []string{ModuleWorkerURL}, Immutable: true, MutatesTarget: true},
		{Path: "actorBindings[0].resource", ResourceUID: "actor-a", AllowedForms: []string{ActorNamespaceURL}, Immutable: true, MutatesTarget: true},
		{Path: "workflowBindings[0].resource", ResourceUID: "workflow-a", AllowedForms: []string{DurableWorkflowURL}, Immutable: true, MutatesTarget: true},
		{Path: "containerBindings[0].resource", ResourceUID: "container-a", AllowedForms: []string{ContainerURL}, Immutable: true, MutatesTarget: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("version references = %#v, want %#v", got, want)
	}

	consumer := map[string]any{
		"queue": edgeTestRef("queue-a"), "worker": edgeTestRef("worker-a"), "deadLetterQueue": edgeTestRef("queue-dlq"),
		"maxBatchSize": 1, "maxBatchTimeoutSeconds": 0, "maxConcurrency": 1, "maxRetries": 0, "retryDelaySeconds": 0,
	}
	got, err = ExtractReferences(QueueConsumerURL, consumer)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Path != "queue" || got[1].Path != "worker" || got[2].Path != "deadLetterQueue" {
		t.Errorf("queue consumer reference declaration order = %#v", got)
	}
	if got[2].Immutable || !got[2].MutatesTarget || !reflect.DeepEqual(got[2].AllowedForms, []string{AtLeastOnceQueueURL}) {
		t.Errorf("deadLetterQueue reference metadata = %#v", got[2])
	}

	for _, form := range []string{WorkerEndpointURL, WorkerCustomDomainURL} {
		refs, err := ExtractReferences(form, edgeTestValidSpecs()[form])
		if err != nil {
			t.Fatalf("ExtractReferences(%s): %v", form, err)
		}
		if len(refs) != 1 || refs[0].Path != "worker" || !refs[0].Immutable || !refs[0].MutatesTarget {
			t.Errorf("%s worker reference = %#v, want immutable+mutatesTarget", form, refs)
		}
	}
}

func TestRequiresReplaceAndValidateUpdateMatrix(t *testing.T) {
	t.Parallel()
	specs := edgeTestValidSpecs()
	for _, formURL := range URLs() {
		if replace, err := RequiresReplace(formURL, specs[formURL], specs[formURL]); err != nil || replace {
			t.Errorf("%s unchanged RequiresReplace = (%v, %v)", formURL, replace, err)
		}
	}
	tests := []struct {
		name    string
		form    string
		before  map[string]any
		after   map[string]any
		replace bool
	}{
		{
			name: "container workload revision can update in place", form: ContainerURL,
			before: edgeTestValidSpecs()[ContainerURL],
			after:  mergeEdgeSpec(edgeTestValidSpecs()[ContainerURL], map[string]any{"workloadRevision": "r2"}),
		},
		{
			name: "queue retention can update in place", form: AtLeastOnceQueueURL,
			before: edgeTestValidSpecs()[AtLeastOnceQueueURL],
			after:  map[string]any{"messageRetentionSeconds": 120},
		},
		{
			name: "deployment versions can update in place", form: WorkerDeploymentURL,
			before: specs[WorkerDeploymentURL],
			after: map[string]any{"worker": edgeTestRef("worker-a"), "versions": []any{
				map[string]any{"workerVersion": edgeTestRef("version-a"), "weight": 8000},
				map[string]any{"workerVersion": edgeTestRef("version-b"), "weight": 2000},
			}},
		},
		{
			name: "deployment worker replacement", form: WorkerDeploymentURL,
			before:  edgeTestValidSpecs()[WorkerDeploymentURL],
			after:   map[string]any{"worker": edgeTestRef("worker-b"), "versions": []any{map[string]any{"workerVersion": edgeTestRef("version-a"), "weight": 10000}}},
			replace: true,
		},
		{
			name: "cron expression can update in place", form: WorkerCronTriggerURL,
			before: edgeTestValidSpecs()[WorkerCronTriggerURL],
			after:  map[string]any{"worker": edgeTestRef("worker-a"), "cron": "15 1 * * *"},
		},
		{
			name: "cron pins Worker", form: WorkerCronTriggerURL,
			before:  specs[WorkerCronTriggerURL],
			after:   mergeEdgeSpec(specs[WorkerCronTriggerURL], map[string]any{"worker": edgeTestRef("worker-b")}),
			replace: true,
		},
		{
			name: "queue consumer retry policy can update in place", form: QueueConsumerURL,
			before: edgeTestValidSpecs()[QueueConsumerURL],
			after:  mergeEdgeSpec(edgeTestValidSpecs()[QueueConsumerURL], map[string]any{"maxRetries": 5}),
		},
		{
			name: "queue consumer queue replacement", form: QueueConsumerURL,
			before:  edgeTestValidSpecs()[QueueConsumerURL],
			after:   mergeEdgeSpec(edgeTestValidSpecs()[QueueConsumerURL], map[string]any{"queue": edgeTestRef("queue-b")}),
			replace: true,
		},
		{
			name: "queue consumer pins Worker", form: QueueConsumerURL,
			before:  specs[QueueConsumerURL],
			after:   mergeEdgeSpec(specs[QueueConsumerURL], map[string]any{"worker": edgeTestRef("worker-b")}),
			replace: true,
		},
		{
			name: "dead letter queue can update in place", form: QueueConsumerURL,
			before: specs[QueueConsumerURL],
			after:  mergeEdgeSpec(specs[QueueConsumerURL], map[string]any{"deadLetterQueue": edgeTestRef("queue-b")}),
		},
		{
			name: "ordinary immutable reference replacement", form: WorkerEndpointURL,
			before:  edgeTestValidSpecs()[WorkerEndpointURL],
			after:   map[string]any{"worker": edgeTestRef("worker-b")},
			replace: true,
		},
		{
			name: "worker version spec replacement", form: WorkerVersionURL,
			before:  edgeTestValidSpecs()[WorkerVersionURL],
			after:   mergeEdgeSpec(edgeTestValidSpecs()[WorkerVersionURL], map[string]any{"bundle": edgeTestRef("bundle-b")}),
			replace: true,
		},
		{
			name: "equivalent hostname spelling preserves identity", form: WorkerCustomDomainURL,
			before: specs[WorkerCustomDomainURL],
			after:  mergeEdgeSpec(specs[WorkerCustomDomainURL], map[string]any{"hostname": "API.Example.COM."}),
		},
		{
			name: "different hostname requires replacement", form: WorkerCustomDomainURL,
			before:  specs[WorkerCustomDomainURL],
			after:   mergeEdgeSpec(specs[WorkerCustomDomainURL], map[string]any{"hostname": "api2.example.com"}),
			replace: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := RequiresReplace(test.form, test.before, test.after)
			if err != nil {
				t.Fatalf("RequiresReplace error: %v", err)
			}
			if got != test.replace {
				t.Errorf("RequiresReplace = %v, want %v", got, test.replace)
			}
			err = ValidateUpdate(test.form, test.before, test.after)
			if test.replace && err == nil {
				t.Error("ValidateUpdate accepted immutable change")
			}
			if !test.replace && err != nil {
				t.Errorf("ValidateUpdate rejected in-place change: %v", err)
			}
		})
	}
	if replace, err := RequiresReplace(WorkerEndpointURL, map[string]any{}, map[string]any{"worker": edgeTestRef("worker-b")}); err == nil || replace {
		t.Errorf("RequiresReplace should propagate invalid previous spec, got (%v, %v)", replace, err)
	}
}

func TestPrivateInputSupportAndValidation(t *testing.T) {
	t.Parallel()
	for _, formURL := range URLs() {
		want := formURL == WorkerVersionURL || formURL == ContainerURL
		if got := SupportsPrivateInputs(formURL); got != want {
			t.Errorf("SupportsPrivateInputs(%s) = %v, want %v", formURL, got, want)
		}
	}
	if SupportsPrivateInputs(ModuleWorkerURL + "/") {
		t.Error("private-input support accepted a non-exact Form URL")
	}

	if err := ValidatePrivateInputs(WorkerVersionURL, map[string]any{
		"worker": edgeTestRef("worker-a"), "bundle": edgeTestRef("bundle-a"), "handlers": []any{},
		"requiredSensitiveVars": []any{"TOKEN", "SECRET"},
	}, map[string]string{"TOKEN": "token-value", "SECRET": "secret-value"}); err != nil {
		t.Errorf("complete private inputs rejected: %v", err)
	}
	for _, bad := range []map[string]string{
		{"TOKEN": "token-value"},
		{"TOKEN": "token-value", "SECRET": "secret-value", "EXTRA": "x"},
		{"TOKEN": "", "SECRET": "secret-value"},
		{"TOKEN": "bad\x00value", "SECRET": "secret-value"},
	} {
		if err := ValidatePrivateInputs(WorkerVersionURL, map[string]any{
			"worker": edgeTestRef("worker-a"), "bundle": edgeTestRef("bundle-a"), "handlers": []any{},
			"requiredSensitiveVars": []any{"TOKEN", "SECRET"},
		}, bad); err == nil {
			t.Errorf("ValidatePrivateInputs accepted invalid map %#v", bad)
		}
	}
	if err := ValidatePrivateInputs(ModuleWorkerURL, map[string]any{}, map[string]string{}); err != nil {
		t.Errorf("unsupported Form should accept an empty private-input map: %v", err)
	}
	if err := ValidatePrivateInputs(ModuleWorkerURL, map[string]any{}, map[string]string{"TOKEN": "value"}); err == nil {
		t.Error("unsupported Form accepted non-empty private inputs")
	}
	if err := ValidatePrivateInputs(ContainerURL, map[string]any{"requiredSensitiveVars": []string{"TOKEN"}}, map[string]string{"TOKEN": "value"}); err != nil {
		t.Errorf("failed to validate private inputs against the declared names: %v", err)
	}
}

func TestPrivateInputUnicodeAndByteLimits(t *testing.T) {
	t.Parallel()
	for _, formURL := range []string{WorkerVersionURL, ContainerURL} {
		t.Run(formURL, func(t *testing.T) {
			spec := edgeTestValidSpecs()[formURL]
			const maximumScalars = 16384
			boundary := strings.Repeat("🐙", maximumScalars)
			spec["requiredSensitiveVars"] = []string{"TOKEN"}
			if err := ValidatePrivateInputs(formURL, spec, map[string]string{"TOKEN": boundary}); err != nil {
				t.Fatalf("rejected %d scalars and %d bytes: %v", maximumScalars, len(boundary), err)
			}
			for _, value := range []string{strings.Repeat("x", maximumScalars+1), "\xff"} {
				if err := ValidatePrivateInputs(formURL, spec, map[string]string{"TOKEN": value}); err == nil {
					t.Error("accepted too many scalars or invalid UTF-8")
				}
			}
			spec["requiredSensitiveVars"] = []string{"TOKEN", "SECOND"}
			if err := ValidatePrivateInputs(formURL, spec, map[string]string{"TOKEN": boundary, "SECOND": "x"}); err == nil {
				t.Error("accepted an aggregate of 65537 bytes")
			}
			if err := ValidatePrivateInputs(formURL, spec, map[string]string{"TOKEN": boundary, "EXTRA": "x"}); err == nil {
				t.Error("accepted equal-sized maps with different names")
			}
		})
	}
}

func TestWorkerVersionAssetsAndVars(t *testing.T) {
	t.Parallel()
	assets := map[string]any{"bundle": edgeTestRef("assets"), "runWorkerFirst": false, "notFoundHandling": "none"}
	static := map[string]any{"worker": edgeTestRef("worker"), "assets": assets, "handlers": []any{}}
	normalized, err := NormalizeSpec(WorkerVersionURL, static)
	if err != nil {
		t.Fatalf("invalid static-only version: %v", err)
	}
	if !reflect.DeepEqual(normalized["vars"], map[string]any{}) ||
		!reflect.DeepEqual(normalized["requiredSensitiveVars"], []any{}) {
		t.Errorf("wrong static-only defaults: %#v", normalized)
	}
	for _, extra := range []map[string]any{
		{"assets": mergeEdgeSpec(assets, map[string]any{"runWorkerFirst": true})},
		{"vars": map[string]any{"V": nil}},
		{"requiredSensitiveVars": []string{"TOKEN"}},
		{"handlers": []string{"fetch"}},
		{"containerBindings": []any{map[string]any{"name": "C", "resource": edgeTestRef("container")}}},
	} {
		if _, err := NormalizeSpec(WorkerVersionURL, mergeEdgeSpec(static, extra)); err == nil {
			t.Errorf("static-only version accepted %#v", extra)
		}
	}
	withFetch := mergeEdgeSpec(static, map[string]any{
		"bundle": edgeTestRef("bundle"), "handlers": []string{"fetch"},
		"assets": mergeEdgeSpec(assets, map[string]any{"runWorkerFirst": true}),
	})
	if _, err := NormalizeSpec(WorkerVersionURL, withFetch); err != nil {
		t.Errorf("runWorkerFirst with fetch was rejected: %v", err)
	}

	var deep any = 1
	for range 8 {
		deep = []any{deep}
	}
	withFetch["vars"] = map[string]any{"Outer": deep, "Number": json.Number("1.00e0")}
	if _, err := NormalizeSpec(WorkerVersionURL, withFetch); err != nil {
		t.Errorf("vars container at depth 8 was rejected: %v", err)
	}
	for _, invalid := range []any{[]any{deep}, math.Inf(1), json.Number("1e309"), strings.Repeat("界", 8193)} {
		withFetch["vars"] = map[string]any{"V": invalid}
		if _, err := NormalizeSpec(WorkerVersionURL, withFetch); err == nil {
			t.Errorf("vars accepted invalid value of type %T", invalid)
		}
	}
}
