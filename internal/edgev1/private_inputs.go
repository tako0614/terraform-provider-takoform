package edgev1

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var secretNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

func sensitiveNames(spec map[string]any) ([]any, error) {
	names, err := optionalArray(spec, 64, "requiredSensitiveVars")
	if err != nil {
		return nil, err
	}
	return sortedNames(names, "requiredSensitiveVars", secretNameRE.MatchString)
}

// SupportsPrivateInputs reports whether the exact Edge Form accepts private inputs.
func SupportsPrivateInputs(formURL string) bool {
	return formURL == WorkerVersionURL || formURL == ContainerURL
}

// ValidatePrivateInputs validates a complete supplied private-input map against
// the spec's declared names. Validate the public spec separately with NormalizeSpec.
func ValidatePrivateInputs(formURL string, spec map[string]any, inputs map[string]string) error {
	if _, ok := KindForURL(formURL); !ok {
		return fmt.Errorf("unsupported exact Form URL %q", formURL)
	}
	if !SupportsPrivateInputs(formURL) {
		if len(inputs) != 0 {
			return errors.New("this Form does not accept private inputs")
		}
		return nil
	}
	names, err := sensitiveNames(spec)
	if err != nil {
		return err
	}
	const mismatch = "private input names must match all declared sensitive variables"
	if len(names) != len(inputs) {
		return errors.New(mismatch)
	}
	bytes := 0
	for _, name := range names {
		value, ok := inputs[name.(string)]
		if !ok {
			return errors.New(mismatch)
		}
		if _, err := stringValue(value, 1, 16384, "private input value"); err != nil {
			return err
		}
		if strings.ContainsRune(value, 0) {
			return errors.New("private input values cannot contain NUL")
		}
		bytes += len(value)
	}
	if bytes > 65536 {
		return errors.New("private inputs exceed the total byte limit")
	}
	return nil
}
