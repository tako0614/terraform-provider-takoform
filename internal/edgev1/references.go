package edgev1

import (
	"fmt"
	"strings"
)

// ResourceReference describes an exact Resource UID reference in a Form spec.
type ResourceReference struct {
	Path          string
	ResourceUID   string
	AllowedForms  []string
	Immutable     bool
	MutatesTarget bool
}

type referenceRule struct {
	path, form               string
	immutable, mutatesTarget bool
}

func referenceRules(formURL string) []referenceRule {
	attachedWorker := referenceRule{"worker", ModuleWorkerURL, true, true}
	worker := referenceRule{"worker", ModuleWorkerURL, true, false}
	switch formURL {
	case ActorNamespaceURL, DurableWorkflowURL, WorkerCronTriggerURL:
		return []referenceRule{attachedWorker}
	case WorkerEndpointURL, WorkerCustomDomainURL:
		return []referenceRule{worker}
	case QueueConsumerURL:
		return []referenceRule{
			{"queue", AtLeastOnceQueueURL, true, true},
			attachedWorker,
			{"deadLetterQueue", AtLeastOnceQueueURL, false, true},
		}
	case SQLiteMigrationApplicationURL:
		return []referenceRule{
			{"database", SQLiteDatabaseURL, true, true},
			{"migrationSet", SQLiteMigrationSetURL, true, false},
		}
	case WorkerDeploymentURL:
		return []referenceRule{
			attachedWorker,
			{"versions[].workerVersion", WorkerVersionURL, false, false},
		}
	case WorkerVersionURL:
		rules := []referenceRule{
			worker,
			{"bundle", WorkerBundleURL, true, false},
			{"assets.bundle", StaticAssetBundleURL, true, false},
		}
		for _, target := range bindingTargets {
			rules = append(rules, referenceRule{target.field + "[].resource", target.form, true, true})
		}
		return rules
	default:
		return nil
	}
}

// ExtractReferences validates the spec and extracts references in declaration
// order. Indexes in paths refer to the supplied spec, including unsorted arrays.
func ExtractReferences(formURL string, spec map[string]any) ([]ResourceReference, error) {
	if _, err := NormalizeSpec(formURL, spec); err != nil {
		return nil, err
	}
	refs := []ResourceReference{}
	for _, rule := range referenceRules(formURL) {
		emit := func(value any, path string) {
			if value != nil {
				refs = append(refs, ResourceReference{
					Path:          path,
					ResourceUID:   objectValue(value)["resourceUid"].(string),
					AllowedForms:  []string{rule.form},
					Immutable:     rule.immutable,
					MutatesTarget: rule.mutatesTarget,
				})
			}
		}
		field, child, nested := strings.Cut(rule.path, ".")
		if key, list := strings.CutSuffix(field, "[]"); list {
			for i, item := range arrayValue(spec[key]) {
				emit(objectValue(item)[child], fmt.Sprintf("%s[%d].%s", key, i, child))
			}
		} else if nested {
			emit(objectValue(spec[field])[child], rule.path)
		} else {
			emit(spec[field], rule.path)
		}
	}
	return refs, nil
}
