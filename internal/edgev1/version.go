package edgev1

import (
	"errors"
	"fmt"
	"slices"
)

var bindingTargets = [...]struct{ field, form string }{
	{"kvBindings", EdgeKVNamespaceURL},
	{"bucketBindings", ObjectBucketURL},
	{"sqliteBindings", SQLiteDatabaseURL},
	{"queueProducerBindings", AtLeastOnceQueueURL},
	{"serviceBindings", ModuleWorkerURL},
	{"actorBindings", ActorNamespaceURL},
	{"workflowBindings", DurableWorkflowURL},
	{"containerBindings", ContainerURL},
}

func normalizeVersionSpec(spec map[string]any) (map[string]any, error) {
	fields := []string{"worker", "bundle", "handlers", "vars", "requiredSensitiveVars", "assets"}
	for _, binding := range bindingTargets {
		fields = append(fields, binding.field)
	}
	if err := only(spec, fields...); err != nil {
		return nil, err
	}
	worker, err := resourceRef(spec["worker"], "worker")
	if err != nil {
		return nil, err
	}
	rawHandlers, err := array(spec["handlers"], 0, 3, "handlers")
	if err != nil {
		return nil, err
	}
	handlers, err := sortedNames(rawHandlers, "handlers", isHandler)
	if err != nil {
		return nil, err
	}
	names, err := sensitiveNames(spec)
	if err != nil {
		return nil, err
	}
	vars := map[string]any{}
	if raw, present := spec["vars"]; present {
		object := objectValue(raw)
		if object == nil {
			return nil, errors.New("vars must be an object")
		}
		normalized, err := normalizeVars(object, 0)
		if err != nil {
			return nil, err
		}
		vars = normalized.(map[string]any)
	}
	result := map[string]any{
		"worker": worker, "handlers": handlers, "vars": vars, "requiredSensitiveVars": names,
	}
	environment := make(map[string]bool, len(vars)+len(names))
	for name := range vars {
		environment[name] = true
	}
	for _, value := range names {
		name := value.(string)
		if environment[name] {
			return nil, fmt.Errorf("duplicate environment name %q", name)
		}
		environment[name] = true
	}
	for _, binding := range bindingTargets {
		bindings, err := normalizeBindings(spec, binding.field, environment)
		if err != nil {
			return nil, err
		}
		result[binding.field] = bindings
	}
	if raw, present := spec["bundle"]; present {
		bundle, err := resourceRef(raw, "bundle")
		if err != nil {
			return nil, err
		}
		result["bundle"] = bundle
	}
	if raw, present := spec["assets"]; present {
		assets, err := normalizeAssets(raw, slices.Contains(handlers, "fetch"))
		if err != nil {
			return nil, err
		}
		result["assets"] = assets
	}
	if result["bundle"] == nil && (result["assets"] == nil || len(handlers) != 0 || len(environment) != 0) {
		return nil, errors.New("a static-only WorkerVersion requires assets and an empty execution environment")
	}
	return result, nil
}

func isHandler(name string) bool {
	return name == "fetch" || name == "scheduled" || name == "queue"
}

func sortedNames(values []any, field string, valid func(string) bool) ([]any, error) {
	names := make([]string, len(values))
	for i, value := range values {
		name, ok := value.(string)
		if !ok || !valid(name) {
			return nil, fmt.Errorf("%s[%d] is invalid", field, i)
		}
		names[i] = name
	}
	slices.Sort(names)
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			return nil, fmt.Errorf("%s contains duplicate names", field)
		}
	}
	return asAnySlice(names), nil
}

func normalizeBindings(spec map[string]any, field string, environment map[string]bool) ([]any, error) {
	items, err := optionalArray(spec, 64, field)
	if err != nil {
		return nil, err
	}
	bindings := make(map[string]map[string]any, len(items))
	for i, raw := range items {
		path := fmt.Sprintf("%s[%d]", field, i)
		item, err := closedObject(raw, path, "name", "resource")
		if err != nil {
			return nil, err
		}
		name, ok := item["name"].(string)
		if !ok || !nameRE.MatchString(name) {
			return nil, fmt.Errorf("%s.name is invalid", path)
		}
		if environment[name] {
			return nil, fmt.Errorf("duplicate environment name %q", name)
		}
		resource, err := resourceRef(item["resource"], path+".resource")
		if err != nil {
			return nil, err
		}
		environment[name] = true
		bindings[name] = map[string]any{"name": name, "resource": resource}
	}
	return sortedObjects(bindings), nil
}

func normalizeAssets(value any, hasFetch bool) (map[string]any, error) {
	assets, err := closedObject(value, "assets", "bundle", "runWorkerFirst", "notFoundHandling")
	if err != nil {
		return nil, err
	}
	runWorkerFirst, ok := assets["runWorkerFirst"].(bool)
	if !ok {
		return nil, errors.New("assets.runWorkerFirst must be a boolean")
	}
	if runWorkerFirst && !hasFetch {
		return nil, errors.New("runWorkerFirst requires the fetch handler")
	}
	bundle, err := resourceRef(assets["bundle"], "assets.bundle")
	if err != nil {
		return nil, err
	}
	handling, ok := assets["notFoundHandling"].(string)
	if !ok || (handling != "none" && handling != "single_page_application") {
		return nil, errors.New("assets.notFoundHandling must be none or single_page_application")
	}
	return map[string]any{"bundle": bundle, "runWorkerFirst": runWorkerFirst, "notFoundHandling": handling}, nil
}

func normalizeVars(value any, depth int) (any, error) {
	switch value := value.(type) {
	case nil, bool:
		return value, nil
	case string:
		return stringValue(value, 0, 8192, "vars string")
	}
	if n, ok := number(value); ok {
		// Normalize negative zero to the Host's canonical JSON number.
		if n == 0 {
			return float64(0), nil
		}
		return n, nil
	}
	if depth > 8 {
		return nil, errors.New("vars exceeds maximum nesting depth")
	}
	if items := arrayValue(value); items != nil {
		if len(items) > 64 {
			return nil, errors.New("vars arrays must contain at most 64 elements")
		}
		normalized := make([]any, len(items))
		for i, item := range items {
			v, err := normalizeVars(item, depth+1)
			if err != nil {
				return nil, err
			}
			normalized[i] = v
		}
		return normalized, nil
	}
	object := objectValue(value)
	if object == nil || len(object) > 64 {
		return nil, errors.New("vars must contain JSON values and at most 64 keys per object")
	}
	normalized := make(map[string]any, len(object))
	for key, item := range object {
		if !varRE.MatchString(key) {
			return nil, errors.New("invalid vars key")
		}
		v, err := normalizeVars(item, depth+1)
		if err != nil {
			return nil, err
		}
		normalized[key] = v
	}
	return normalized, nil
}
