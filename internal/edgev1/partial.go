package edgev1

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type unknownValue struct{}

// Unknown is a sentinel for ValidatePartialSpec representing a plan-time value
// that is not yet known and must not fail static validation.
var Unknown any = unknownValue{}

func isUnknown(value any) bool {
	_, ok := value.(unknownValue)
	return ok
}

// ValidatePartialSpec validates all known scalar and structural invariants of a
// desired spec while permitting Unknown placeholders for values not yet known at
// plan time (such as sibling Resource UIDs). Never fails solely because a field
// or element is Unknown.
func ValidatePartialSpec(formURL string, spec map[string]any) error {
	if _, ok := KindForURL(formURL); !ok {
		return fmt.Errorf("unsupported exact Form URL %q", formURL)
	}
	if spec == nil {
		return errors.New("expected a spec object")
	}
	switch formURL {
	case ModuleWorkerURL, EdgeKVNamespaceURL, ObjectBucketURL, SQLiteDatabaseURL:
		return only(spec)
	case WorkerBundleURL, SQLiteMigrationSetURL, StaticAssetBundleURL:
		return validatePartialArtifactSpec(spec)
	case WorkerVersionURL:
		return validatePartialVersionSpec(spec)
	case WorkerDeploymentURL:
		return validatePartialDeploymentSpec(spec)
	case WorkerEndpointURL:
		return validatePartialRefs(spec, "worker")
	case WorkerCronTriggerURL, WorkerCustomDomainURL, ActorNamespaceURL, DurableWorkflowURL:
		return validatePartialWorkerAttachment(formURL, spec)
	case SQLiteMigrationApplicationURL:
		return validatePartialRefs(spec, "database", "migrationSet")
	case AtLeastOnceQueueURL:
		return validatePartialQueueSpec(spec)
	case QueueConsumerURL:
		return validatePartialQueueConsumerSpec(spec)
	case ContainerURL:
		return validatePartialContainerSpec(spec)
	default:
		return fmt.Errorf("missing spec normalizer for %s", formURL)
	}
}

func validatePartialRef(value any, field string) (string, bool, error) {
	if isUnknown(value) {
		return "", false, nil
	}
	object, err := closedObject(value, field, "resourceUid")
	if err != nil {
		return "", false, err
	}
	raw := object["resourceUid"]
	if isUnknown(raw) {
		return "", false, nil
	}
	uid, ok := raw.(string)
	if !ok || !uidRE.MatchString(uid) {
		return "", false, fmt.Errorf("%s.resourceUid must be an exact Resource UID", field)
	}
	return uid, true, nil
}

func validatePartialRefs(spec map[string]any, fields ...string) error {
	if err := only(spec, fields...); err != nil {
		return err
	}
	for _, field := range fields {
		if _, _, err := validatePartialRef(spec[field], field); err != nil {
			return err
		}
	}
	return nil
}

func validatePartialArtifactSpec(spec map[string]any) error {
	if err := only(spec, "artifact"); err != nil {
		return err
	}
	if isUnknown(spec["artifact"]) {
		return nil
	}
	artifact, err := closedObject(spec["artifact"], "artifact", "url", "sha256")
	if err != nil {
		return err
	}
	if !isUnknown(artifact["url"]) {
		raw, err := stringValue(artifact["url"], 1, 8192, "artifact.url")
		if err != nil {
			return err
		}
		if !validArtifactURL(raw) {
			return errors.New("artifact.url must be public HTTPS without credentials, query, or fragment")
		}
	}
	if !isUnknown(artifact["sha256"]) {
		digest, ok := artifact["sha256"].(string)
		if !ok || !digestRE.MatchString(digest) {
			return errors.New("artifact.sha256 must be 64 lowercase hexadecimal characters")
		}
	}
	return nil
}

func validatePartialWorkerAttachment(formURL string, spec map[string]any) error {
	field := "className"
	switch formURL {
	case WorkerCronTriggerURL:
		field = "cron"
	case WorkerCustomDomainURL:
		field = "hostname"
	}
	if err := only(spec, "worker", field); err != nil {
		return err
	}
	if _, _, err := validatePartialRef(spec["worker"], "worker"); err != nil {
		return err
	}
	raw := spec[field]
	if isUnknown(raw) {
		return nil
	}
	value, _ := raw.(string)
	switch field {
	case "cron":
		if !isEdgeCron(value, nil) {
			return errors.New("cron must be a valid five-field UTC expression")
		}
	case "hostname":
		if _, ok := CanonicalCustomDomainHostname(value); !ok {
			return errors.New("hostname must be an ASCII DNS name")
		}
	case "className":
		if !nameRE.MatchString(value) || slices.Contains(reservedClasses, value) {
			return errors.New("className must be a strict ECMAScript binding identifier")
		}
	}
	return nil
}

func validatePartialQueueSpec(spec map[string]any) error {
	if err := only(spec, "deliveryDelaySeconds", "messageRetentionSeconds"); err != nil {
		return err
	}
	if !isUnknown(spec["messageRetentionSeconds"]) {
		if _, err := integer(spec["messageRetentionSeconds"], 60, 1209600, "messageRetentionSeconds"); err != nil {
			return err
		}
	}
	if value, present := spec["deliveryDelaySeconds"]; present && !isUnknown(value) {
		if _, err := integer(value, 0, 43200, "deliveryDelaySeconds"); err != nil {
			return err
		}
	}
	return nil
}

func validatePartialQueueConsumerSpec(spec map[string]any) error {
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
		return err
	}
	if _, _, err := validatePartialRef(spec["worker"], "worker"); err != nil {
		return err
	}
	queueUID, queueKnown, err := validatePartialRef(spec["queue"], "queue")
	if err != nil {
		return err
	}
	if value, present := spec["deadLetterQueue"]; present && !isUnknown(value) {
		dlqUID, dlqKnown, err := validatePartialRef(value, "deadLetterQueue")
		if err != nil {
			return err
		}
		if queueKnown && dlqKnown && dlqUID == queueUID {
			return errors.New("a queue cannot be its own dead letter queue")
		}
	}
	for _, bound := range bounds {
		if isUnknown(spec[bound.field]) {
			continue
		}
		if _, err := integer(spec[bound.field], bound.min, bound.max, bound.field); err != nil {
			return err
		}
	}
	return nil
}

func validatePartialDeploymentSpec(spec map[string]any) error {
	if err := only(spec, "worker", "versions"); err != nil {
		return err
	}
	if _, _, err := validatePartialRef(spec["worker"], "worker"); err != nil {
		return err
	}
	if isUnknown(spec["versions"]) {
		return nil
	}
	items, err := array(spec["versions"], 1, 8, "versions")
	if err != nil {
		return err
	}
	allWeightsKnown := true
	total := 0
	seenUIDs := make(map[string]bool, len(items))
	for i, value := range items {
		if isUnknown(value) {
			allWeightsKnown = false
			continue
		}
		itemPath := fmt.Sprintf("versions[%d]", i)
		item, err := closedObject(value, itemPath, "workerVersion", "weight")
		if err != nil {
			return err
		}
		uid, uidKnown, err := validatePartialRef(item["workerVersion"], itemPath+".workerVersion")
		if err != nil {
			return err
		}
		if uidKnown {
			if seenUIDs[uid] {
				return errors.New("duplicate workerVersion UID")
			}
			seenUIDs[uid] = true
		}
		if isUnknown(item["weight"]) {
			allWeightsKnown = false
			continue
		}
		weight, err := integer(item["weight"], 1, 10000, itemPath+".weight")
		if err != nil {
			return err
		}
		total += weight
	}
	if allWeightsKnown && total != 10000 {
		return errors.New("version weights must sum to 10000")
	}
	return nil
}

func validatePartialContainerSpec(spec map[string]any) error {
	if err := only(spec, "image", "httpPort", "healthPath", "workloadRevision", "environment", "requiredSensitiveVars", "outboundInternet"); err != nil {
		return err
	}
	if !isUnknown(spec["image"]) {
		image, err := stringValue(spec["image"], 1, 512, "image")
		if err != nil || !validContainerImage(image) {
			return errors.New("image must be a digest-pinned OCI reference with an explicit public registry")
		}
	}
	if !isUnknown(spec["httpPort"]) {
		if _, err := integer(spec["httpPort"], 1, 65535, "httpPort"); err != nil {
			return err
		}
	}
	if !isUnknown(spec["healthPath"]) {
		healthPath, err := stringValue(spec["healthPath"], 1, 2048, "healthPath")
		if err != nil || !validContainerHealthPath(healthPath) {
			return errors.New("healthPath must be a valid absolute probe path")
		}
	}
	if !isUnknown(spec["workloadRevision"]) {
		revision, err := stringValue(spec["workloadRevision"], 1, 128, "workloadRevision")
		if err != nil || !containerRevision.MatchString(revision) {
			return errors.New("workloadRevision must be a valid revision identifier")
		}
	}

	envKeys := make(map[string]bool)
	if raw, present := spec["environment"]; present && !isUnknown(raw) {
		parsed := objectValue(raw)
		if parsed == nil || len(parsed) > 64 {
			return errors.New("environment must be an object of at most 64 strings")
		}
		for name, val := range parsed {
			if !containerEnvName.MatchString(name) || reservedContainerName(name) {
				return errors.New("invalid Container environment entry")
			}
			envKeys[name] = true
			if isUnknown(val) {
				continue
			}
			s, err := stringValue(val, 0, 4096, "environment."+name)
			if err != nil || strings.ContainsRune(s, 0) {
				return errors.New("invalid Container environment entry")
			}
		}
	}

	if raw, present := spec["requiredSensitiveVars"]; present && !isUnknown(raw) {
		names, _, err := validatePartialNames(raw, 0, 64, "requiredSensitiveVars", secretNameRE.MatchString)
		if err != nil {
			return err
		}
		for _, name := range names {
			if reservedContainerName(name) {
				return errors.New("invalid Container private-input name")
			}
			if envKeys[name] {
				return errors.New("public environment and private input names must be distinct")
			}
		}
	}

	if raw, present := spec["outboundInternet"]; present && !isUnknown(raw) {
		if _, ok := raw.(bool); !ok {
			return errors.New("outboundInternet must be a boolean")
		}
	}
	return nil
}

func validatePartialVersionSpec(spec map[string]any) error {
	fields := []string{"worker", "bundle", "handlers", "vars", "requiredSensitiveVars", "assets"}
	for _, binding := range bindingTargets {
		fields = append(fields, binding.field)
	}
	if err := only(spec, fields...); err != nil {
		return err
	}
	if _, _, err := validatePartialRef(spec["worker"], "worker"); err != nil {
		return err
	}

	var handlers []string
	handlersAllKnown := false
	if !isUnknown(spec["handlers"]) {
		var err error
		handlers, handlersAllKnown, err = validatePartialNames(spec["handlers"], 0, 3, "handlers", isHandler)
		if err != nil {
			return err
		}
	}

	environment := make(map[string]bool)
	if raw, present := spec["vars"]; present && !isUnknown(raw) {
		object := objectValue(raw)
		if object == nil {
			return errors.New("vars must be an object")
		}
		if _, err := normalizeVars(object, 0); err != nil {
			return err
		}
		for name := range object {
			environment[name] = true
		}
	}

	if raw, present := spec["requiredSensitiveVars"]; present && !isUnknown(raw) {
		names, _, err := validatePartialNames(raw, 0, 64, "requiredSensitiveVars", secretNameRE.MatchString)
		if err != nil {
			return err
		}
		for _, name := range names {
			if environment[name] {
				return fmt.Errorf("duplicate environment name %q", name)
			}
			environment[name] = true
		}
	}

	for _, binding := range bindingTargets {
		raw, present := spec[binding.field]
		if !present || isUnknown(raw) {
			continue
		}
		items, err := array(raw, 0, 64, binding.field)
		if err != nil {
			return err
		}
		for i, itemRaw := range items {
			if isUnknown(itemRaw) {
				continue
			}
			itemPath := fmt.Sprintf("%s[%d]", binding.field, i)
			item, err := closedObject(itemRaw, itemPath, "name", "resource")
			if err != nil {
				return err
			}
			if !isUnknown(item["name"]) {
				name, ok := item["name"].(string)
				if !ok || !nameRE.MatchString(name) {
					return fmt.Errorf("%s.name is invalid", itemPath)
				}
				if environment[name] {
					return fmt.Errorf("duplicate environment name %q", name)
				}
				environment[name] = true
			}
			if _, _, err := validatePartialRef(item["resource"], itemPath+".resource"); err != nil {
				return err
			}
		}
	}

	bundleRaw, hasBundle := spec["bundle"]
	if hasBundle && !isUnknown(bundleRaw) {
		if _, _, err := validatePartialRef(bundleRaw, "bundle"); err != nil {
			return err
		}
	}

	assetsRaw, hasAssets := spec["assets"]
	if hasAssets && !isUnknown(assetsRaw) {
		assets, err := closedObject(assetsRaw, "assets", "bundle", "runWorkerFirst", "notFoundHandling")
		if err != nil {
			return err
		}
		if !isUnknown(assets["runWorkerFirst"]) {
			runWorkerFirst, ok := assets["runWorkerFirst"].(bool)
			if !ok {
				return errors.New("assets.runWorkerFirst must be a boolean")
			}
			if runWorkerFirst && handlersAllKnown && !slices.Contains(handlers, "fetch") {
				return errors.New("runWorkerFirst requires the fetch handler")
			}
		}
		if _, _, err := validatePartialRef(assets["bundle"], "assets.bundle"); err != nil {
			return err
		}
		if !isUnknown(assets["notFoundHandling"]) {
			handling, ok := assets["notFoundHandling"].(string)
			if !ok || (handling != "none" && handling != "single_page_application") {
				return errors.New("assets.notFoundHandling must be none or single_page_application")
			}
		}
	}

	if !hasBundle && !isUnknown(assetsRaw) {
		if !hasAssets || len(handlers) != 0 || len(environment) != 0 {
			return errors.New("a static-only WorkerVersion requires assets and an empty execution environment")
		}
	}
	return nil
}

func validatePartialNames(raw any, minLen, maxLen int, field string, valid func(string) bool) ([]string, bool, error) {
	items, err := array(raw, minLen, maxLen, field)
	if err != nil {
		return nil, false, err
	}
	seen := make(map[string]bool, len(items))
	names := make([]string, 0, len(items))
	allKnown := true
	for i, value := range items {
		if isUnknown(value) {
			allKnown = false
			continue
		}
		name, ok := value.(string)
		if !ok || !valid(name) {
			return nil, false, fmt.Errorf("%s[%d] is invalid", field, i)
		}
		if seen[name] {
			return nil, false, fmt.Errorf("%s contains duplicate names", field)
		}
		seen[name] = true
		names = append(names, name)
	}
	return names, allKnown, nil
}
