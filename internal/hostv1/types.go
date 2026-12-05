// Package hostv1 is an HTTP client for the Takoform v1 Host protocol.
package hostv1

import (
	"encoding/json"
	"time"
)

const (
	APIVersion    = "takoform.com/v1"
	DiscoveryPath = "/.well-known/takoform"
)

type Options struct {
	AllowInsecureLoopback bool
	// TokenSource, when set, is called before each authenticated request to obtain
	// the current Bearer token (for example, re-reading a rotated token file).
	TokenSource func() (string, error)
	// MaxRetries enables bounded retries for 429/503 on idempotent GETs and 429 on
	// idempotency-keyed mutations (reusing the exact Idempotency-Key). Zero disables retries.
	MaxRetries int
	// MaxRetryAfter caps the longest Retry-After delay the client will wait before retrying.
	// Defaults to 30s when MaxRetries > 0.
	MaxRetryAfter time.Duration
}

type Discovery struct {
	API            string                     `json:"api"`
	BaseURL        string                     `json:"baseUrl"`
	Name           string                     `json:"name,omitempty" wire:"reference"`
	Documentation  string                     `json:"documentation,omitempty" wire:"browser"`
	Authentication Authentication             `json:"authentication"`
	PublicForms    bool                       `json:"publicForms"`
	Login          bool                       `json:"login"`
	PrivateInputs  bool                       `json:"privateInputs"`
	Extensions     map[string]json.RawMessage `json:"extensions"`
	Limits         Limits                     `json:"limits"`
	Settlement     *SettlementDiscovery       `json:"settlement,omitempty"`
}

type Authentication struct {
	Schemes       []string `json:"schemes" wire:"scheme"`
	Documentation string   `json:"documentation,omitempty" wire:"browser"`
}

type Limits struct {
	MaxRequestBytes         int64 `json:"maxRequestBytes" wire:"positive"`
	MaxPageSize             int64 `json:"maxPageSize" wire:"positive"`
	ReplayWindowSeconds     int64 `json:"replayWindowSeconds" wire:"positive"`
	OperationTimeoutSeconds int64 `json:"operationTimeoutSeconds,omitempty" wire:"positive"`
}

type PrincipalInfo struct {
	Principal string  `json:"principal" wire:"nonempty"`
	Label     *string `json:"label" wire:"nullable"`
	Actor     *string `json:"actor,omitempty" wire:"nullable"`
	SessionID *string `json:"sessionId,omitempty" wire:"nullable,id"`
}

type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"nextCursor" wire:"nullable"`
}

type PageOptions struct {
	Limit int64
	// Pass the previous page's NextCursor to continue the traversal.
	Cursor *string
}

type FormSupport struct {
	Form          string   `json:"form" wire:"exact"`
	Update        bool     `json:"update"`
	PrivateInputs bool     `json:"privateInputs"`
	Interfaces    []string `json:"interfaces" wire:"exact"`
}

type ResourceFilters struct {
	Name            string
	ClientReference *string
	Form            string
	Interface       string
	Phase           string
	References      string
	AllowanceID     string
}

type OperationFilters struct {
	ResourceUID     string
	Status          string
	ClientReference *string
}

type Extensions map[string]any

type CreateResourceRequest struct {
	IdempotencyKey  string         `json:"-"`
	Form            string         `json:"form"`
	Name            string         `json:"name"`
	ClientReference *string        `json:"clientReference,omitempty"`
	Spec            map[string]any `json:"spec"`
	// Non-nil empty inputs send {}. Nil omits the member.
	PrivateInputs *map[string]string        `json:"privateInputs,omitempty"`
	Settlement    *CreateResourceSettlement `json:"settlement,omitempty"`
	Extensions    Extensions                `json:"extensions,omitempty"`
}

type UpdateResourceRequest struct {
	IdempotencyKey     string             `json:"-"`
	ExpectedGeneration int64              `json:"-"`
	Spec               map[string]any     `json:"spec"`
	PrivateInputs      *map[string]string `json:"privateInputs,omitempty"`
	Force              *bool              `json:"force,omitempty"`
	Extensions         Extensions         `json:"extensions,omitempty"`
}

type DeleteResourceRequest struct {
	IdempotencyKey     string
	ExpectedGeneration int64
}

type ConfirmedState struct {
	Generation int64          `json:"generation" wire:"generation"`
	Spec       map[string]any `json:"spec"`
}

type ResourceError struct {
	Code    string `json:"code" wire:"errorCode"`
	Message string `json:"message"`
	Action  string `json:"action" wire:"action"`
	Effect  string `json:"effect" wire:"failureEffect"`
	At      string `json:"at" wire:"timestamp"`
}

type Resource struct {
	UID             string           `json:"uid" wire:"id"`
	Form            string           `json:"form" wire:"exact"`
	Name            string           `json:"name" wire:"id"`
	ClientReference *string          `json:"clientReference" wire:"nullable,reference"`
	Generation      int64            `json:"generation" wire:"generation"`
	Confirmed       *ConfirmedState  `json:"confirmed" wire:"nullable"`
	ObservedAt      *string          `json:"observedAt" wire:"nullable,timestamp"`
	Phase           string           `json:"phase" wire:"phase"`
	Spec            map[string]any   `json:"spec"`
	Observed        map[string]any   `json:"observed"`
	Output          map[string]any   `json:"output"`
	LastOperation   string           `json:"lastOperation" wire:"id"`
	LastError       *ResourceError   `json:"lastError" wire:"nullable"`
	CreatedAt       string           `json:"createdAt" wire:"timestamp"`
	Billing         *ResourceBilling `json:"settlement,omitempty"`
}

type Operation struct {
	ID              string               `json:"id" wire:"id"`
	ResourceUID     string               `json:"resourceUid" wire:"id"`
	ClientReference *string              `json:"clientReference,omitempty" wire:"nullable,reference"`
	Action          string               `json:"action" wire:"action"`
	Generation      int64                `json:"generation" wire:"generation"`
	Status          string               `json:"status" wire:"operationStatus"`
	Reconciling     bool                 `json:"reconciling"`
	Effect          string               `json:"effect"`
	CreatedAt       string               `json:"createdAt" wire:"timestamp"`
	UpdatedAt       string               `json:"updatedAt" wire:"timestamp"`
	Error           *OperationError      `json:"error,omitempty"`
	Settlement      *OperationSettlement `json:"settlement,omitempty"`
	RetryAfter      time.Duration        `json:"-"`
}

type OperationError struct {
	Code    string `json:"code" wire:"errorCode"`
	Message string `json:"message"`
}

type StartLoginRequest struct {
	ClientName string     `json:"clientName,omitempty"`
	Extensions Extensions `json:"extensions,omitempty"`
}

type LoginPending struct {
	ID                  string `json:"id" wire:"id"`
	Status              string `json:"status"`
	VerificationURL     string `json:"verificationUrl" wire:"browser"`
	UserCode            string `json:"userCode" wire:"nonempty"`
	PollSecret          string `json:"pollSecret" wire:"nonempty"`
	ExpiresAt           string `json:"expiresAt" wire:"timestamp"`
	PollIntervalSeconds int64  `json:"pollIntervalSeconds" wire:"positive"`
}

type LoginSession struct {
	ID         string  `json:"id" wire:"id"`
	Principal  string  `json:"principal" wire:"nonempty"`
	Label      *string `json:"label" wire:"nullable"`
	Actor      *string `json:"actor,omitempty" wire:"nullable"`
	ClientName *string `json:"clientName" wire:"nullable,clientName"`
	CreatedAt  string  `json:"createdAt" wire:"timestamp"`
	LastUsedAt *string `json:"lastUsedAt" wire:"nullable,timestamp"`
	ExpiresAt  *string `json:"expiresAt" wire:"nullable,timestamp"`
	Current    bool    `json:"current"`
}

type LoginCredential struct {
	Scheme string `json:"scheme" wire:"bearerScheme"`
	Token  string `json:"token" wire:"loginToken"`
}

// LoginResult is the outcome of login initiation or one poll. StartLogin
// fills Pending for an interactive attempt. An approved result carries both
// Session and Credential. PollLogin returns the caller's next polling delay
// when the server sends Retry-After.
type LoginResult struct {
	ID            string
	Status        string
	Pending       *LoginPending
	ExpiresAt     string
	Session       *LoginSession
	Credential    *LoginCredential
	RetryAfter    time.Duration
	HasRetryAfter bool
}
