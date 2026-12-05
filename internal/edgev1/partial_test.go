package edgev1

import (
	"strings"
	"testing"
)

func TestValidatePartialSpecRejectsKnownInvariantsAndAllowsUnknowns(t *testing.T) {
	validDigest := strings.Repeat("a", 64)
	validImage := "ghcr.io/example/app@sha256:" + validDigest
	unknownRef := map[string]any{"resourceUid": Unknown}

	for _, tc := range []struct {
		name    string
		form    string
		spec    map[string]any
		wantErr string
	}{
		{
			name: "WorkerDeployment rejects bad weight sum with unknown UIDs",
			form: WorkerDeploymentURL,
			spec: map[string]any{
				"worker": unknownRef,
				"versions": []any{
					map[string]any{"workerVersion": unknownRef, "weight": 6000},
					map[string]any{"workerVersion": unknownRef, "weight": 3000},
				},
			},
			wantErr: "sum to 10000",
		},
		{
			name: "WorkerDeployment rejects out of range weight even with unknown sibling weight",
			form: WorkerDeploymentURL,
			spec: map[string]any{
				"worker": unknownRef,
				"versions": []any{
					map[string]any{"workerVersion": unknownRef, "weight": 0},
					map[string]any{"workerVersion": unknownRef, "weight": Unknown},
				},
			},
			wantErr: "1 to 10000",
		},
		{
			name: "WorkerDeployment allows valid weights with unknown UIDs",
			form: WorkerDeploymentURL,
			spec: map[string]any{
				"worker": unknownRef,
				"versions": []any{
					map[string]any{"workerVersion": unknownRef, "weight": 5000},
					map[string]any{"workerVersion": unknownRef, "weight": 5000},
				},
			},
		},
		{
			name: "WorkerDeployment allows partial unknown weights",
			form: WorkerDeploymentURL,
			spec: map[string]any{
				"worker": unknownRef,
				"versions": []any{
					map[string]any{"workerVersion": unknownRef, "weight": 5000},
					map[string]any{"workerVersion": unknownRef, "weight": Unknown},
				},
			},
		},
		{
			name: "WorkerDeployment allows completely unknown versions",
			form: WorkerDeploymentURL,
			spec: map[string]any{
				"worker":   unknownRef,
				"versions": Unknown,
			},
		},
		{
			name:    "WorkerCronTrigger rejects invalid cron with unknown worker",
			form:    WorkerCronTriggerURL,
			spec:    map[string]any{"worker": unknownRef, "cron": "not a cron"},
			wantErr: "cron",
		},
		{
			name: "WorkerCronTrigger allows valid cron with unknown worker",
			form: WorkerCronTriggerURL,
			spec: map[string]any{"worker": unknownRef, "cron": "*/5 * * * *"},
		},
		{
			name: "WorkerCronTrigger allows unknown cron",
			form: WorkerCronTriggerURL,
			spec: map[string]any{"worker": unknownRef, "cron": Unknown},
		},
		{
			name:    "WorkerCustomDomain rejects invalid hostname with unknown worker",
			form:    WorkerCustomDomainURL,
			spec:    map[string]any{"worker": unknownRef, "hostname": "not a valid host"},
			wantErr: "hostname",
		},
		{
			name: "WorkerCustomDomain allows valid hostname with unknown worker",
			form: WorkerCustomDomainURL,
			spec: map[string]any{"worker": unknownRef, "hostname": "API.EXAMPLE.COM."},
		},
		{
			name: "WorkerCustomDomain allows unknown hostname",
			form: WorkerCustomDomainURL,
			spec: map[string]any{"worker": unknownRef, "hostname": Unknown},
		},
		{
			name:    "AtLeastOnceQueue rejects retention below bounds with unknown delay",
			form:    AtLeastOnceQueueURL,
			spec:    map[string]any{"messageRetentionSeconds": 30, "deliveryDelaySeconds": Unknown},
			wantErr: "messageRetentionSeconds",
		},
		{
			name:    "AtLeastOnceQueue rejects delay above bounds with unknown retention",
			form:    AtLeastOnceQueueURL,
			spec:    map[string]any{"messageRetentionSeconds": Unknown, "deliveryDelaySeconds": 43201},
			wantErr: "deliveryDelaySeconds",
		},
		{
			name: "AtLeastOnceQueue allows unknown fields",
			form: AtLeastOnceQueueURL,
			spec: map[string]any{"messageRetentionSeconds": Unknown, "deliveryDelaySeconds": Unknown},
		},
		{
			name: "Container rejects invalid port with unknown env value",
			form: ContainerURL,
			spec: map[string]any{
				"image": validImage, "httpPort": 70000, "healthPath": "/healthz", "workloadRevision": "rev-1",
				"environment": map[string]any{"WORKER_URL": Unknown},
			},
			wantErr: "httpPort",
		},
		{
			name: "Container rejects non-digest image with unknown env value",
			form: ContainerURL,
			spec: map[string]any{
				"image": "ghcr.io/example/app:latest", "httpPort": 8080, "healthPath": "/healthz", "workloadRevision": "rev-1",
				"environment": map[string]any{"WORKER_URL": Unknown},
			},
			wantErr: "image",
		},
		{
			name: "Container rejects invalid healthPath with unknown env value",
			form: ContainerURL,
			spec: map[string]any{
				"image": validImage, "httpPort": 8080, "healthPath": "relative/path", "workloadRevision": "rev-1",
				"environment": map[string]any{"WORKER_URL": Unknown},
			},
			wantErr: "healthPath",
		},
		{
			name: "Container allows valid known fields with unknown env value and unknown scalars",
			form: ContainerURL,
			spec: map[string]any{
				"image": Unknown, "httpPort": Unknown, "healthPath": Unknown, "workloadRevision": Unknown,
				"environment": map[string]any{"WORKER_URL": Unknown},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePartialSpec(tc.form, tc.spec)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
