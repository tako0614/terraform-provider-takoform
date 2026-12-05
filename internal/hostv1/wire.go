package hostv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

const (
	maxSafeInteger = 9007199254740991
	maxGeneration  = 999999999999999
)

var (
	identifierPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{16,128}$`)
	bearerPattern      = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	timestampPattern   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,3})?Z$`)
	decimalPattern     = regexp.MustCompile(`^(0|[1-9][0-9]{0,25})(\.[0-9]{1,8})?$`)
	capPattern         = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})(\.[0-9]{1,8})?$`)
	currencyPattern    = regexp.MustCompile(`^[A-Z]{3}$`)
	wirePatterns       = map[string]*regexp.Regexp{
		"scheme":          regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$"),
		"errorCode":       regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`),
		"action":          regexp.MustCompile(`^(create|update|delete)$`),
		"billableAction":  regexp.MustCompile(`^(create|update)$`),
		"failureEffect":   regexp.MustCompile(`^(none|partial|unknown)$`),
		"phase":           regexp.MustCompile(`^(pending|idle|deleting|error)$`),
		"operationStatus": regexp.MustCompile(`^(pending|succeeded|failed)$`),
		"taxMode":         regexp.MustCompile(`^(exclusive|inclusive)$`),
		"billingModel":    regexp.MustCompile(`^(prepaid|postpaid|authorize_capture)$`),
		"refundPolicy":    regexp.MustCompile(`^(full|minus_rail_fee|credit_only|none)$`),
		"chargeKind":      regexp.MustCompile(`^(action|metered)$`),
		"pricing":         regexp.MustCompile(`^(metered|free|included)$`),
		"receiptKind":     regexp.MustCompile(`^(funding|invoice|credit_note)$`),
		"closeReason":     regexp.MustCompile(`^(client_requested|expired|funding_failed|host_terminated)$`),
		"allowanceStatus": regexp.MustCompile(`^(pending|active|exhausted|closing|closed)$`),
		"holdStatus":      regexp.MustCompile(`^(held|captured|released)$`),
		"quantity":        regexp.MustCompile(`^(0|[1-9][0-9]{0,17})$`),
		"unitQuantity":    regexp.MustCompile(`^[1-9][0-9]{0,17}$`),
	}
)

// ValidateIdentifier checks the Takoform v1 identifier grammar used for
// Resource names, UIDs, Operation IDs, Offering IDs, and Allowance IDs.
func ValidateIdentifier(value string) bool {
	return identifierPattern.MatchString(value)
}

// ValidateClientReference checks the Takoform v1 clientReference grammar
// (valid UTF-8 of at most 128 Unicode scalar values).
func ValidateClientReference(value string) bool {
	return validString("reference", value, false)
}

func validString(rule, value string, allowLoopback bool) bool {
	if pattern := wirePatterns[rule]; pattern != nil {
		return pattern.MatchString(value)
	}
	switch rule {
	case "":
		return true
	case "id":
		return identifierPattern.MatchString(value)
	case "exact":
		return ValidateExactURL(value, false) == nil
	case "browser":
		_, err := parseBrowserURL(value, allowLoopback)
		return err == nil
	case "timestamp":
		_, err := parseTimestamp(value)
		return err == nil
	case "asset":
		return currencyPattern.MatchString(value) || ValidateExactURL(value, false) == nil
	case "decimal":
		return decimalPattern.MatchString(value)
	case "cap":
		return capPattern.MatchString(value)
	case "reference":
		return utf8.ValidString(value) && utf8.RuneCountInString(value) <= 128
	case "clientName":
		return value != "" && validString("reference", value, false)
	case "nonempty":
		return value != ""
	case "bearerScheme":
		return value == "Bearer"
	case "loginToken":
		return len(value) >= 32 && bearerPattern.MatchString(value)
	default:
		return false
	}
}

func parseTimestamp(value string) (time.Time, error) {
	if !timestampPattern.MatchString(value) {
		return time.Time{}, errors.New("invalid timestamp")
	}
	return time.Parse(time.RFC3339Nano, value)
}

func validGeneration(value int64) bool { return value >= 1 && value <= maxGeneration }

func validPositiveInteger(value int64) bool { return value >= 1 && value <= maxSafeInteger }

type wireValidator interface {
	validateWire() error
}

// decodeWire applies exact member names and distinguishes missing, null, and
// zero values. It ignores new response members as required by Core §6. Only
// protocol fields use safe-integer rules. Form-defined JSON stays opaque.
func decodeWire(data []byte, out any, allowLoopback bool) error {
	if err := jsonv2.Validate(data); err != nil {
		return err
	}
	return readWire(bytes.TrimSpace(data), reflect.ValueOf(out).Elem(), "", allowLoopback)
}

func readWire(raw json.RawMessage, dst reflect.Value, rule string, allowLoopback bool) error {
	kind := dst.Kind()
	switch kind {
	case reflect.Pointer:
		dst.Set(reflect.New(dst.Type().Elem()))
		return readWire(raw, dst.Elem(), rule, allowLoopback)
	case reflect.Struct:
		return readWireObject(raw, dst, allowLoopback)
	case reflect.Slice:
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil || items == nil {
			return errors.New("expected an array")
		}
		dst.Set(reflect.MakeSlice(dst.Type(), len(items), len(items)))
		for i, item := range items {
			if err := readWire(item, dst.Index(i), rule, allowLoopback); err != nil {
				return fmt.Errorf("item %d: %w", i, err)
			}
		}
	case reflect.Map:
		if raw[0] != '{' {
			return errors.New("expected an object")
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(dst.Addr().Interface()); err != nil {
			return errors.New("invalid object")
		}
	case reflect.Int64:
		// Integer uses the decoded JSON number, so 1.0 and 1e0 also denote 1.
		n, err := strconv.ParseFloat(string(raw), 64)
		if err != nil || n < 0 || n > maxSafeInteger || math.Trunc(n) != n ||
			rule == "positive" && n == 0 || rule == "generation" && !validGeneration(int64(n)) ||
			rule == "precision" && n > 8 {
			return errors.New("invalid integer")
		}
		dst.SetInt(int64(n))
	case reflect.String, reflect.Bool:
		// encoding/json treats null as a no-op when decoding into scalars.
		if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, dst.Addr().Interface()) != nil ||
			kind == reflect.String && !validString(rule, dst.String(), allowLoopback) {
			return errors.New("invalid value")
		}
	default:
		return errors.New("unsupported wire type")
	}
	return nil
}

func readWireObject(raw json.RawMessage, dst reflect.Value, allowLoopback bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New("expected an object")
	}
	for i := range dst.NumField() {
		field := dst.Type().Field(i)
		name, option, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		rule := field.Tag.Get("wire")
		nullable := rule == "nullable" || strings.HasPrefix(rule, "nullable,")
		if nullable {
			rule = strings.TrimPrefix(strings.TrimPrefix(rule, "nullable"), ",")
		}
		value, present := fields[name]
		if !present && option == "omitempty" || present && nullable && bytes.Equal(value, []byte("null")) {
			continue
		}
		if !present {
			return fmt.Errorf("missing %s", name)
		}
		if err := readWire(value, dst.Field(i), rule, allowLoopback); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if validator, ok := dst.Addr().Interface().(wireValidator); ok {
		return validator.validateWire()
	}
	return nil
}

func (o *Operation) UnmarshalJSON(data []byte) error {
	var decoded Operation
	if err := decodeWire(data, &decoded, false); err != nil {
		return err
	}
	*o = decoded
	return nil
}

func (o *Operation) validateWire() error {
	knownIncomplete := o.Effect == "none" || o.Effect == "partial"
	switch o.Status {
	case "pending":
		if o.Reconciling && o.Effect == "unknown" || !o.Reconciling && knownIncomplete {
			return nil
		}
	case "succeeded":
		if !o.Reconciling && o.Effect == "complete" && o.Error == nil {
			return nil
		}
	case "failed":
		if !o.Reconciling && (knownIncomplete || o.Effect == "unknown") && o.Error != nil {
			return nil
		}
	}
	return errors.New("invalid operation state")
}

func (r *Resource) validateWire() error {
	if r.Confirmed != nil && r.Confirmed.Generation > r.Generation ||
		r.Phase == "idle" && r.LastError != nil || r.Phase == "error" && r.LastError == nil {
		return errors.New("invalid resource state")
	}
	return nil
}

func (f *FormSupport) validateWire() error {
	if !slices.IsSorted(f.Interfaces) {
		return errors.New("interfaces must be sorted")
	}
	for i := 1; i < len(f.Interfaces); i++ {
		if f.Interfaces[i-1] == f.Interfaces[i] {
			return errors.New("duplicate interface")
		}
	}
	return nil
}

func (s *SettlementDiscovery) validateWire() error {
	seen := make(map[[2]string]bool, len(s.PaymentMethods))
	for _, m := range s.PaymentMethods {
		key := [2]string{m.Method, m.Asset}
		if seen[key] {
			return errors.New("duplicate payment method and asset")
		}
		seen[key] = true
	}
	return nil
}

func (m *PaymentMethodSupport) validateWire() error {
	if m.BillingModel == "authorize_capture" && (m.SupportsStanding || m.MaxWindowSeconds == nil) {
		return errors.New("invalid authorize_capture window")
	}
	if compareAmounts(m.MinAmount, m.MaxAmount) > 0 {
		return errors.New("invalid payment method amount range")
	}
	return nil
}

func (c *TariffComponent) validateWire() error {
	if c.Kind == "action" && c.Action != "" && c.Price != "" && c.Meter == "" && c.UnitQuantity == "" && c.UnitPrice == "" ||
		c.Kind == "metered" && c.Meter != "" && c.UnitQuantity != "" && c.UnitPrice != "" && c.Action == "" && c.Price == "" {
		return nil
	}
	return errors.New("invalid tariff component")
}

func (o *Offering) validateWire() error {
	seen := make(map[string]bool, len(o.Components))
	actions := make(map[string]bool, 2)
	for _, c := range o.Components {
		if seen[c.ID] || c.Kind == "action" && actions[c.Action] ||
			o.Pricing != "metered" && (positiveAmount(c.Price) || positiveAmount(c.UnitPrice)) {
			return errors.New("invalid offering components")
		}
		seen[c.ID] = true
		actions[c.Action] = true
	}
	methods := make(map[string]bool, len(o.AcceptedMethods))
	for _, method := range o.AcceptedMethods {
		if methods[method] {
			return errors.New("duplicate accepted payment method")
		}
		methods[method] = true
	}
	return nil
}

func (b *BillingSummary) validateWire() error {
	start, _ := parseTimestamp(b.PeriodStart)
	end, _ := parseTimestamp(b.PeriodEnd)
	if !start.Before(end) {
		return errors.New("invalid billing period")
	}
	return nil
}

func (a *NextAction) validateWire() error {
	if a.Kind == "redirect" && a.URL == "" {
		return errors.New("missing redirect URL")
	}
	return nil
}

func (a *Allowance) validateWire() error {
	if (a.Status == "closed") != (a.Settlement != nil) {
		return errors.New("invalid allowance settlement state")
	}
	return nil
}

func (u *UsageRecord) validateWire() error {
	if u.Kind == "action" {
		if u.OperationID != nil && u.Meter == nil && u.Quantity == nil && u.PeriodStart == nil && u.PeriodEnd == nil {
			return nil
		}
	} else if u.OperationID == nil && u.Meter != nil && u.Quantity != nil && u.PeriodStart != nil && u.PeriodEnd != nil {
		start, _ := parseTimestamp(*u.PeriodStart)
		end, _ := parseTimestamp(*u.PeriodEnd)
		if !start.After(end) {
			return nil
		}
	}
	return errors.New("invalid usage record")
}

func positiveAmount(amount DecimalAmount) bool { return strings.Trim(string(amount), "0.") != "" }

func compareAmounts(a, b DecimalAmount) int {
	wholeA, fracA, _ := strings.Cut(string(a), ".")
	wholeB, fracB, _ := strings.Cut(string(b), ".")
	if len(wholeA) != len(wholeB) {
		return len(wholeA) - len(wholeB)
	}
	if whole := strings.Compare(wholeA, wholeB); whole != 0 {
		return whole
	}
	return strings.Compare(strings.TrimRight(fracA, "0"), strings.TrimRight(fracB, "0"))
}
