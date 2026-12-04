package hostv1

import "time"

// DecimalAmount preserves the Host's base-10 monetary representation.
type DecimalAmount string

type SettlementDiscovery struct {
	PublicOfferings        bool                   `json:"publicOfferings"`
	TaxMode                string                 `json:"taxMode" wire:"taxMode"`
	TermsURL               string                 `json:"termsUrl" wire:"browser"`
	ReconcileLimitSeconds  int64                  `json:"reconcileLimitSeconds" wire:"positive"`
	UsageDelayLimitSeconds int64                  `json:"usageDelayLimitSeconds" wire:"positive"`
	PaymentMethods         []PaymentMethodSupport `json:"paymentMethods"`
	ExitGraceSeconds       int64                  `json:"exitGraceSeconds,omitempty" wire:"positive"`
}

type PaymentMethodSupport struct {
	Method            string        `json:"method" wire:"exact"`
	Label             string        `json:"label,omitempty"`
	Asset             string        `json:"asset" wire:"asset"`
	BillingModel      string        `json:"billingModel" wire:"billingModel"`
	MinAmount         DecimalAmount `json:"minAmount" wire:"decimal"`
	MaxAmount         DecimalAmount `json:"maxAmount" wire:"cap"`
	SupportsStanding  bool          `json:"supportsStanding"`
	MaxWindowSeconds  *int64        `json:"maxWindowSeconds" wire:"nullable"`
	SupportsTopUp     bool          `json:"supportsTopUp"`
	RefundPolicy      string        `json:"refundPolicy" wire:"refundPolicy"`
	Autonomous        bool          `json:"autonomous"`
	ChallengeRequired bool          `json:"challengeRequired,omitempty"`
}

type OfferingRef struct {
	ID       string `json:"id" wire:"id"`
	Revision string `json:"revision" wire:"id"`
}

type TariffComponent struct {
	ID           string        `json:"id" wire:"id"`
	Kind         string        `json:"kind" wire:"chargeKind"`
	Action       string        `json:"action,omitempty" wire:"billableAction"`
	Price        DecimalAmount `json:"price,omitempty" wire:"decimal"`
	Meter        string        `json:"meter,omitempty" wire:"exact"`
	UnitQuantity string        `json:"unitQuantity,omitempty" wire:"unitQuantity"`
	UnitPrice    DecimalAmount `json:"unitPrice,omitempty" wire:"decimal"`
}

type Offering struct {
	ID               string            `json:"id" wire:"id"`
	Revision         string            `json:"revision" wire:"id"`
	Form             string            `json:"form" wire:"exact"`
	Pricing          string            `json:"pricing" wire:"pricing"`
	Asset            string            `json:"asset" wire:"asset"`
	TaxMode          string            `json:"taxMode" wire:"taxMode"`
	BillingPrecision int64             `json:"billingPrecision" wire:"precision"`
	Components       []TariffComponent `json:"components"`
	ExitGraceSeconds int64             `json:"exitGraceSeconds" wire:"positive"`
	AcceptedMethods  []string          `json:"acceptedMethods" wire:"exact"`
	TermsURL         string            `json:"termsUrl" wire:"browser"`
}

type ReceiptSummary struct {
	ID        string        `json:"id" wire:"id"`
	Kind      string        `json:"kind" wire:"receiptKind"`
	IssuedAt  string        `json:"issuedAt" wire:"timestamp"`
	Asset     string        `json:"asset" wire:"asset"`
	Subtotal  DecimalAmount `json:"subtotal" wire:"decimal"`
	TaxAmount DecimalAmount `json:"taxAmount" wire:"decimal"`
	Total     DecimalAmount `json:"total" wire:"decimal"`
	URL       *string       `json:"url" wire:"nullable,browser"`
}

type CurrencySummary struct {
	Asset            string        `json:"asset" wire:"asset"`
	EstimatedSpend   DecimalAmount `json:"estimatedSpend" wire:"decimal"`
	BilledSpend      DecimalAmount `json:"billedSpend" wire:"decimal"`
	AvailableBalance DecimalAmount `json:"availableBalance" wire:"decimal"`
	ActiveAllowances int64         `json:"activeAllowances"`
}

type BillingSummary struct {
	Principal      string            `json:"principal" wire:"nonempty"`
	PeriodStart    string            `json:"periodStart" wire:"timestamp"`
	PeriodEnd      string            `json:"periodEnd" wire:"timestamp"`
	AsOf           string            `json:"asOf" wire:"timestamp"`
	Currencies     []CurrencySummary `json:"currencies"`
	LatestReceipts []ReceiptSummary  `json:"latestReceipts"`
}

type NextAction struct {
	Kind         string         `json:"kind"`
	URL          string         `json:"url,omitempty" wire:"browser"`
	Instructions string         `json:"instructions,omitempty"`
	Data         map[string]any `json:"data,omitempty"`
}

type AllowanceSettlement struct {
	SettledAt      string        `json:"settledAt" wire:"timestamp"`
	CloseReason    string        `json:"closeReason" wire:"closeReason"`
	FinalAmount    DecimalAmount `json:"finalAmount" wire:"decimal"`
	TaxAmount      DecimalAmount `json:"taxAmount" wire:"decimal"`
	BilledAmount   DecimalAmount `json:"billedAmount" wire:"decimal"`
	RefundedAmount DecimalAmount `json:"refundedAmount" wire:"decimal"`
	ReceiptURL     *string       `json:"receiptUrl" wire:"nullable,browser"`
}

type Allowance struct {
	ID              string               `json:"id" wire:"id"`
	Asset           string               `json:"asset" wire:"asset"`
	Method          string               `json:"method" wire:"exact"`
	BillingModel    string               `json:"billingModel" wire:"billingModel"`
	ClientReference *string              `json:"clientReference" wire:"nullable,reference"`
	Status          string               `json:"status" wire:"allowanceStatus"`
	MaxAmount       DecimalAmount        `json:"maxAmount" wire:"cap"`
	ChargedAmount   DecimalAmount        `json:"chargedAmount" wire:"decimal"`
	HeldAmount      DecimalAmount        `json:"heldAmount" wire:"decimal"`
	AvailableAmount DecimalAmount        `json:"availableAmount" wire:"decimal"`
	BilledAmount    DecimalAmount        `json:"billedAmount" wire:"decimal"`
	WindowSeconds   *int64               `json:"windowSeconds" wire:"nullable,positive"`
	WindowStartedAt *string              `json:"windowStartedAt" wire:"nullable,timestamp"`
	WindowExpiresAt *string              `json:"windowExpiresAt" wire:"nullable,timestamp"`
	StoppedAt       *string              `json:"stoppedAt" wire:"nullable,timestamp"`
	NextAction      *NextAction          `json:"nextAction" wire:"nullable"`
	ReceiptURL      *string              `json:"receiptUrl" wire:"nullable,browser"`
	FailureMessage  *string              `json:"failureMessage" wire:"nullable"`
	Settlement      *AllowanceSettlement `json:"settlement" wire:"nullable"`
	CreatedAt       string               `json:"createdAt" wire:"timestamp"`
	// HTTPStatus and RetryAfter describe the funding or close attempt. A 202
	// top-up can return an Allowance whose status is already active.
	HTTPStatus int           `json:"-"`
	RetryAfter time.Duration `json:"-"`
}

type CreateAllowanceRequest struct {
	IdempotencyKey    string        `json:"-"`
	PaymentCredential string        `json:"-"`
	Method            string        `json:"method"`
	Asset             string        `json:"asset"`
	MaxAmount         DecimalAmount `json:"maxAmount"`
	// Nil encodes null for a standing Allowance.
	WindowSeconds   *int64     `json:"windowSeconds"`
	ClientReference *string    `json:"clientReference,omitempty"`
	Extensions      Extensions `json:"extensions,omitempty"`
}

type FundAllowanceRequest struct {
	IdempotencyKey    string        `json:"-"`
	PaymentCredential string        `json:"-"`
	AddAmount         DecimalAmount `json:"addAmount,omitempty"`
	ExtendSeconds     int64         `json:"extendSeconds,omitempty"`
	Extensions        Extensions    `json:"extensions,omitempty"`
}

type CreateResourceSettlement struct {
	Offering    OfferingRef `json:"offering"`
	AllowanceID *string     `json:"allowanceId,omitempty"`
}

type ResourceBilling struct {
	AllowanceID      *string     `json:"allowanceId" wire:"nullable,id"`
	Offering         OfferingRef `json:"offering"`
	ExitGraceSeconds int64       `json:"exitGraceSeconds" wire:"positive"`
	ExitDeadline     *string     `json:"exitDeadline" wire:"nullable,timestamp"`
	Paused           bool        `json:"paused"`
}

type UpdateResourceBillingRequest struct {
	IdempotencyKey     string       `json:"-"`
	ExpectedGeneration int64        `json:"-"`
	AllowanceID        *string      `json:"allowanceId,omitempty"`
	Offering           *OfferingRef `json:"offering,omitempty"`
	Extensions         Extensions   `json:"extensions,omitempty"`
}

type OperationSettlement struct {
	AllowanceID string        `json:"allowanceId" wire:"id"`
	HoldAmount  DecimalAmount `json:"holdAmount" wire:"decimal"`
	Status      string        `json:"status" wire:"holdStatus"`
}

type AllowanceFilters struct {
	Status          string
	ClientReference *string
}

type AllowanceUsageFilters struct {
	ResourceUID string
	From        string
	To          string
}

type UsageRecord struct {
	ID          string        `json:"id" wire:"id"`
	AllowanceID string        `json:"allowanceId" wire:"id"`
	ResourceUID string        `json:"resourceUid" wire:"id"`
	OperationID *string       `json:"operationId" wire:"nullable,id"`
	Offering    OfferingRef   `json:"offering"`
	Kind        string        `json:"kind" wire:"chargeKind"`
	ComponentID string        `json:"componentId" wire:"id"`
	Meter       *string       `json:"meter" wire:"nullable,exact"`
	Quantity    *string       `json:"quantity" wire:"nullable,quantity"`
	PeriodStart *string       `json:"periodStart" wire:"nullable,timestamp"`
	PeriodEnd   *string       `json:"periodEnd" wire:"nullable,timestamp"`
	Asset       string        `json:"asset" wire:"asset"`
	Amount      DecimalAmount `json:"amount" wire:"decimal"`
	RecordedAt  string        `json:"recordedAt" wire:"timestamp"`
}
