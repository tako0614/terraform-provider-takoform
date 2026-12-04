package edgev1

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	uidRE           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	digestRE        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nameRE          = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]{0,63}$`)
	varRE           = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,63}$`)
	reservedClasses = strings.Fields("__proto__ arguments eval await break case catch class const continue debugger default delete do else enum export extends false finally for function if implements import in instanceof interface let new null package private protected public return static super switch this throw true try typeof var void while with yield")
)

// NormalizeSpec validates a closed desired spec and returns a fresh object with
// defaults filled and unordered collections sorted. Use a non-nil empty map for
// Forms with an empty spec.
func NormalizeSpec(formURL string, spec map[string]any) (map[string]any, error) {
	if _, ok := KindForURL(formURL); !ok {
		return nil, fmt.Errorf("unsupported exact Form URL %q", formURL)
	}
	switch formURL {
	case ModuleWorkerURL, EdgeKVNamespaceURL, ObjectBucketURL, SQLiteDatabaseURL:
		return normalizeRefs(spec)
	case WorkerBundleURL, SQLiteMigrationSetURL, StaticAssetBundleURL:
		return normalizeArtifactSpec(spec)
	case WorkerVersionURL:
		return normalizeVersionSpec(spec)
	case WorkerDeploymentURL:
		return normalizeDeploymentSpec(spec)
	case WorkerEndpointURL:
		return normalizeRefs(spec, "worker")
	case WorkerCronTriggerURL, WorkerCustomDomainURL, ActorNamespaceURL, DurableWorkflowURL:
		return normalizeWorkerAttachment(formURL, spec)
	case SQLiteMigrationApplicationURL:
		return normalizeRefs(spec, "database", "migrationSet")
	case AtLeastOnceQueueURL:
		return normalizeQueueSpec(spec)
	case QueueConsumerURL:
		return normalizeQueueConsumerSpec(spec)
	case ContainerURL:
		return normalizeContainerSpec(spec)
	default:
		return nil, fmt.Errorf("missing spec normalizer for %s", formURL)
	}
}

func only(spec map[string]any, fields ...string) error {
	if spec == nil {
		return errors.New("expected a spec object")
	}
	for key := range spec {
		if !slices.Contains(fields, key) {
			return fmt.Errorf("unknown field %q", key)
		}
	}
	return nil
}

func objectValue(value any) map[string]any {
	switch value := value.(type) {
	case map[string]any:
		return value
	case map[string]string:
		if value != nil {
			object := make(map[string]any, len(value))
			for k, v := range value {
				object[k] = v
			}
			return object
		}
	}
	return nil
}

func closedObject(value any, field string, keys ...string) (map[string]any, error) {
	object := objectValue(value)
	if err := only(object, keys...); err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	return object, nil
}

func arrayValue(value any) []any {
	switch value := value.(type) {
	case []any:
		return value
	case []string:
		return asAnySlice(value)
	case []map[string]any:
		return asAnySlice(value)
	default:
		return nil
	}
}

func asAnySlice[T any](values []T) []any {
	if values == nil {
		return nil
	}
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}

func array(value any, min, max int, field string) ([]any, error) {
	items := arrayValue(value)
	if items == nil || len(items) < min || len(items) > max {
		return nil, fmt.Errorf("%s must be an array of %d to %d elements", field, min, max)
	}
	return items, nil
}

func optionalArray(spec map[string]any, max int, field string) ([]any, error) {
	if value, present := spec[field]; present {
		return array(value, 0, max, field)
	}
	return []any{}, nil
}

func stringValue(value any, min, max int, field string) (string, error) {
	s, ok := value.(string)
	if !ok || !utf8.ValidString(s) {
		return "", fmt.Errorf("%s must be a valid Unicode string", field)
	}
	if length := utf8.RuneCountInString(s); length < min || length > max {
		return "", fmt.Errorf("%s must have %d to %d characters", field, min, max)
	}
	return s, nil
}

func number(value any) (float64, bool) {
	if n, ok := value.(json.Number); ok {
		raw := string(n)
		if !json.Valid([]byte(raw)) || strings.TrimSpace(raw) != raw {
			return 0, false
		}
		parsed, err := n.Float64()
		return parsed, err == nil && !math.IsInf(parsed, 0)
	}
	// Go callers may supply native numerics. The Host compares JSON numbers
	// as finite, double-precision ECMAScript numbers.
	n := reflect.ValueOf(value)
	switch n.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(n.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(n.Uint()), true
	case reflect.Float32, reflect.Float64:
		f := n.Float()
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func integer(value any, min, max int, field string) (int, error) {
	n, ok := number(value)
	if !ok || n != math.Trunc(n) || n < float64(min) || n > float64(max) {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", field, min, max)
	}
	return int(n), nil
}

func resourceRef(value any, field string) (map[string]any, error) {
	object, err := closedObject(value, field, "resourceUid")
	if err != nil {
		return nil, err
	}
	uid, ok := object["resourceUid"].(string)
	if !ok || !uidRE.MatchString(uid) {
		return nil, fmt.Errorf("%s.resourceUid must be an exact Resource UID", field)
	}
	return map[string]any{"resourceUid": uid}, nil
}

func normalizeRefs(spec map[string]any, fields ...string) (map[string]any, error) {
	if err := only(spec, fields...); err != nil {
		return nil, err
	}
	result := make(map[string]any, len(fields))
	for _, field := range fields {
		ref, err := resourceRef(spec[field], field)
		if err != nil {
			return nil, err
		}
		result[field] = ref
	}
	return result, nil
}

func normalizeArtifactSpec(spec map[string]any) (map[string]any, error) {
	if err := only(spec, "artifact"); err != nil {
		return nil, err
	}
	artifact, err := closedObject(spec["artifact"], "artifact", "url", "sha256")
	if err != nil {
		return nil, err
	}
	raw, err := stringValue(artifact["url"], 1, 8192, "artifact.url")
	if err != nil {
		return nil, err
	}
	if !validArtifactURL(raw) {
		return nil, errors.New("artifact.url must be public HTTPS without credentials, query, or fragment")
	}
	digest, ok := artifact["sha256"].(string)
	if !ok || !digestRE.MatchString(digest) {
		return nil, errors.New("artifact.sha256 must be 64 lowercase hexadecimal characters")
	}
	return map[string]any{"artifact": map[string]any{"url": raw, "sha256": digest}}, nil
}

func normalizeWorkerAttachment(formURL string, spec map[string]any) (map[string]any, error) {
	field := "className"
	switch formURL {
	case WorkerCronTriggerURL:
		field = "cron"
	case WorkerCustomDomainURL:
		field = "hostname"
	}
	if err := only(spec, "worker", field); err != nil {
		return nil, err
	}
	worker, err := resourceRef(spec["worker"], "worker")
	if err != nil {
		return nil, err
	}
	value, _ := spec[field].(string)
	switch field {
	case "cron":
		if !isEdgeCron(value, nil) {
			return nil, errors.New("cron must be a valid five-field UTC expression")
		}
	case "hostname":
		var ok bool
		if value, ok = CanonicalCustomDomainHostname(value); !ok {
			return nil, errors.New("hostname must be an ASCII DNS name")
		}
	case "className":
		if !nameRE.MatchString(value) || slices.Contains(reservedClasses, value) {
			return nil, errors.New("className must be a strict ECMAScript binding identifier")
		}
	}
	return map[string]any{"worker": worker, field: value}, nil
}

func normalizeQueueSpec(spec map[string]any) (map[string]any, error) {
	if err := only(spec, "deliveryDelaySeconds", "messageRetentionSeconds"); err != nil {
		return nil, err
	}
	retention, err := integer(spec["messageRetentionSeconds"], 60, 1209600, "messageRetentionSeconds")
	if err != nil {
		return nil, err
	}
	delay := 0
	if value, present := spec["deliveryDelaySeconds"]; present {
		delay, err = integer(value, 0, 43200, "deliveryDelaySeconds")
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"messageRetentionSeconds": retention, "deliveryDelaySeconds": delay}, nil
}

func normalizeQueueConsumerSpec(spec map[string]any) (map[string]any, error) {
	bounds := [...]struct {
		field    string
		min, max int
	}{
		{"maxBatchSize", 1, 100},
		{"maxBatchTimeoutSeconds", 0, 60},
		{"maxConcurrency", 1, 250},
		{"maxRetries", 0, 100},
		{"retryDelaySeconds", 0, 43200},
	}
	fields := []string{"worker", "queue", "deadLetterQueue"}
	for _, bound := range bounds {
		fields = append(fields, bound.field)
	}
	if err := only(spec, fields...); err != nil {
		return nil, err
	}
	worker, err := resourceRef(spec["worker"], "worker")
	if err != nil {
		return nil, err
	}
	queue, err := resourceRef(spec["queue"], "queue")
	if err != nil {
		return nil, err
	}
	result := map[string]any{"worker": worker, "queue": queue}
	if value, present := spec["deadLetterQueue"]; present {
		dlq, err := resourceRef(value, "deadLetterQueue")
		if err != nil {
			return nil, err
		}
		if dlq["resourceUid"] == queue["resourceUid"] {
			return nil, errors.New("a queue cannot be its own dead letter queue")
		}
		result["deadLetterQueue"] = dlq
	}
	for _, bound := range bounds {
		value, err := integer(spec[bound.field], bound.min, bound.max, bound.field)
		if err != nil {
			return nil, err
		}
		result[bound.field] = value
	}
	return result, nil
}

func normalizeDeploymentSpec(spec map[string]any) (map[string]any, error) {
	if err := only(spec, "worker", "versions"); err != nil {
		return nil, err
	}
	worker, err := resourceRef(spec["worker"], "worker")
	if err != nil {
		return nil, err
	}
	items, err := array(spec["versions"], 1, 8, "versions")
	if err != nil {
		return nil, err
	}
	total := 0
	versions := make(map[string]map[string]any, len(items))
	for i, value := range items {
		path := fmt.Sprintf("versions[%d]", i)
		item, err := closedObject(value, path, "workerVersion", "weight")
		if err != nil {
			return nil, err
		}
		version, err := resourceRef(item["workerVersion"], path+".workerVersion")
		if err != nil {
			return nil, err
		}
		weight, err := integer(item["weight"], 1, 10000, path+".weight")
		if err != nil {
			return nil, err
		}
		uid := version["resourceUid"].(string)
		if _, present := versions[uid]; present {
			return nil, errors.New("duplicate workerVersion UID")
		}
		total += weight
		versions[uid] = map[string]any{"workerVersion": version, "weight": weight}
	}
	if total != 10000 {
		return nil, errors.New("version weights must sum to 10000")
	}
	return map[string]any{"worker": worker, "versions": sortedObjects(versions)}, nil
}

func sortedObjects(objects map[string]map[string]any) []any {
	keys := make([]string, 0, len(objects))
	for key := range objects {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]any, 0, len(keys))
	for _, key := range keys {
		out = append(out, objects[key])
	}
	return out
}

// RequiresReplace compares the immutable portions of two valid, normalized specs.
func RequiresReplace(formURL string, prevSpec, nextSpec map[string]any) (bool, error) {
	before, err := NormalizeSpec(formURL, prevSpec)
	if err != nil {
		return false, fmt.Errorf("previous spec: %w", err)
	}
	after, err := NormalizeSpec(formURL, nextSpec)
	if err != nil {
		return false, fmt.Errorf("next spec: %w", err)
	}
	for field, value := range before {
		if SpecFieldRequiresReplace(formURL, field) && !reflect.DeepEqual(value, after[field]) {
			return true, nil
		}
	}
	for field := range after {
		if _, exists := before[field]; !exists && SpecFieldRequiresReplace(formURL, field) {
			return true, nil
		}
	}
	return false, nil
}

// SpecFieldRequiresReplace reports whether a change to a public spec field
// (using its wire name) requires replacing the Resource.
func SpecFieldRequiresReplace(formURL, field string) bool {
	switch formURL {
	case ContainerURL, AtLeastOnceQueueURL:
		return false
	case WorkerDeploymentURL, WorkerCronTriggerURL:
		return field == "worker"
	case QueueConsumerURL:
		return field == "worker" || field == "queue"
	default:
		return true
	}
}

// ValidateUpdate checks whether the next spec can be applied in place.
func ValidateUpdate(formURL string, prevSpec, nextSpec map[string]any) error {
	replace, err := RequiresReplace(formURL, prevSpec, nextSpec)
	if err != nil {
		return err
	}
	if replace {
		return errors.New("an immutable spec field changed")
	}
	return nil
}
