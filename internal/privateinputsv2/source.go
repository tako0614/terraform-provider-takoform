// Package privateinputsv2 reads caller-supplied Form private inputs
// for an exact Host v2 Space/resource pair. It does not persist or transmit
// values and does not decide whether a Host accepts them.
package privateinputsv2

import (
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

const (
	// EnvironmentVariable contains a JSON object nested by Host Space, resource
	// name, and WorkerVersion private-input name.
	EnvironmentVariable = "TAKOFORM_V2_PRIVATE_INPUTS_JSON"
	// ContainerEnvironmentVariable isolates Container values from WorkerVersion.
	ContainerEnvironmentVariable = "TAKOFORM_V2_CONTAINER_PRIVATE_INPUTS_JSON"

	// MaxDocumentBytes bounds the process-local JSON source.
	MaxDocumentBytes = 1 << 20
	// MaxValueBytes bounds each private value accepted by the Provider runtime
	// input contract.
	MaxValueBytes = 32768
)

var errInvalidSource = errors.New("takoform v2: invalid private-input source")

// Load selects only the values declared by expectedNames at the exact Host
// Space and resource name. An absent source is valid only when no values are
// expected. The returned map is caller-owned; this helper does not retain it.
func Load(space, resourceName string, expectedNames []string) (map[string]string, error) {
	selected, present, err := loadSelected(space, resourceName, expectedNames)
	if err != nil {
		return nil, err
	}
	if !present {
		if len(expectedNames) != 0 {
			return nil, errInvalidSource
		}
		return map[string]string{}, nil
	}
	return selected, nil
}

// LoadOptional selects a map for a new explicit Update. Absence means the
// Provider must omit privateInputs so the Host retains prior values. A
// selected map that is present but incomplete or malformed is an error, never
// silently treated as omission. Create and waiting_input use Load instead.
func LoadOptional(space, resourceName string, expectedNames []string) (map[string]string, bool, error) {
	return loadSelected(space, resourceName, expectedNames)
}

func loadSelected(space, resourceName string, expectedNames []string) (map[string]string, bool, error) {
	if !validHostIdentifier(space) || !validHostIdentifier(resourceName) || !validExpectedNames(expectedNames) {
		return nil, false, errInvalidSource
	}
	root, present, err := readInputDocument(EnvironmentVariable)
	if err != nil || !present {
		return nil, present, err
	}
	return selectInputs(root, space, resourceName, expectedNames, validPrivateValue)
}

// LoadContainerOptional selects the dedicated process-local source and validates
// the Container Form's value bounds without forwarding or persisting it.
func LoadContainerOptional(hostRoot, scope, space, resourceName string, expectedNames []string) (map[string]string, bool, error) {
	if hostRoot == "" || scope == "" {
		return nil, false, errInvalidSource
	}
	root, present, err := readInputDocument(ContainerEnvironmentVariable)
	if err != nil || !present {
		return nil, present, err
	}
	rawHost, present := root[hostRoot]
	if !present {
		return nil, false, nil
	}
	host, ok := rawHost.(map[string]any)
	if !ok {
		return nil, false, errInvalidSource
	}
	rawScope, present := host[scope]
	if !present {
		return nil, false, nil
	}
	selectedScope, ok := rawScope.(map[string]any)
	if !ok {
		return nil, false, errInvalidSource
	}
	values, present, err := selectInputs(selectedScope, space, resourceName, expectedNames, validContainerValue)
	if err != nil || present && !ValidContainerValues(values) {
		return nil, false, errInvalidSource
	}
	return values, present, nil
}

func readInputDocument(variable string) (map[string]any, bool, error) {
	raw, present := os.LookupEnv(variable)
	if !present {
		return nil, false, nil
	}
	if len(raw) > MaxDocumentBytes {
		return nil, false, errInvalidSource
	}

	value, err := jsonv2.Decode([]byte(raw))
	if err != nil {
		return nil, false, errInvalidSource
	}
	root, ok := value.(map[string]any)
	if !ok {
		return nil, false, errInvalidSource
	}
	return root, true, nil
}

func selectInputs(root map[string]any, space, resourceName string, expectedNames []string, validValue func(string) bool) (map[string]string, bool, error) {
	if !validHostIdentifier(space) || !validHostIdentifier(resourceName) || !validExpectedNames(expectedNames) || !validDocumentShape(root, validValue) {
		return nil, false, errInvalidSource
	}

	selectedSpace, ok := root[space]
	if !ok {
		return nil, false, nil
	}
	resources, ok := selectedSpace.(map[string]any)
	if !ok {
		return nil, false, errInvalidSource
	}
	selectedResource, ok := resources[resourceName]
	if !ok {
		return nil, false, nil
	}
	inputs, ok := selectedResource.(map[string]any)
	if !ok {
		return nil, false, errInvalidSource
	}
	if len(inputs) != len(expectedNames) {
		return nil, false, errInvalidSource
	}

	wanted := make(map[string]struct{}, len(expectedNames))
	for _, name := range expectedNames {
		wanted[name] = struct{}{}
	}
	selected := make(map[string]string, len(inputs))
	for name, rawValue := range inputs {
		if _, ok := wanted[name]; !ok {
			return nil, false, errInvalidSource
		}
		value, ok := rawValue.(string)
		if !ok || !validValue(value) {
			return nil, false, errInvalidSource
		}
		selected[name] = value
	}
	return selected, true, nil
}

func validHostIdentifier(value string) bool {
	if len(value) == 0 || len(value) > 128 || !isASCIIAlphaNumeric(value[0]) {
		return false
	}
	for index := 1; index < len(value); index++ {
		character := value[index]
		if !isASCIIAlphaNumeric(character) && character != '.' && character != '_' && character != '-' {
			return false
		}
	}
	return true
}

func isASCIIAlphaNumeric(value byte) bool {
	return value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z' || value >= '0' && value <= '9'
}

func validExpectedNames(names []string) bool {
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !validExpectedName(name) {
			return false
		}
		if _, duplicate := seen[name]; duplicate {
			return false
		}
		seen[name] = struct{}{}
	}
	return true
}

func validExpectedName(name string) bool {
	if len(name) == 0 || len(name) > 64 || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for index := 1; index < len(name); index++ {
		character := name[index]
		if !(character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || character == '_') {
			return false
		}
	}
	return true
}

func validPrivateValue(value string) bool {
	return len(value) > 0 && len(value) <= MaxValueBytes && utf8.ValidString(value) && !strings.ContainsRune(value, '\x00')
}

func validContainerValue(value string) bool {
	return len(value) > 0 && len(value) <= 65536 && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= 16384 && !strings.ContainsRune(value, 0)
}

// ValidContainerValues checks the frozen Form bounds for one exact input map.
func ValidContainerValues(values map[string]string) bool {
	total := 0
	for _, value := range values {
		if !validContainerValue(value) {
			return false
		}
		total += len(value)
		if total > 65536 {
			return false
		}
	}
	return true
}

func validDocumentShape(root map[string]any, validValue func(string) bool) bool {
	for space, rawResources := range root {
		if !validHostIdentifier(space) {
			return false
		}
		resources, ok := rawResources.(map[string]any)
		if !ok {
			return false
		}
		for resourceName, rawInputs := range resources {
			if !validHostIdentifier(resourceName) {
				return false
			}
			inputs, ok := rawInputs.(map[string]any)
			if !ok {
				return false
			}
			for name, rawValue := range inputs {
				if !validExpectedName(name) {
					return false
				}
				value, ok := rawValue.(string)
				if !ok || !validValue(value) {
					return false
				}
			}
		}
	}
	return true
}
