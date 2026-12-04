package hostv1

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (c *Client) StartLogin(ctx context.Context, req StartLoginRequest) (LoginResult, error) {
	if req.ClientName != "" && !validString("clientName", req.ClientName, false) {
		return LoginResult{}, errors.New("takoform v1: invalid login clientName")
	}
	if err := validateExtensions(req.Extensions); err != nil {
		return LoginResult{}, err
	}
	r, err := c.api(ctx, request{method: http.MethodPost, path: "/login", access: public, input: req},
		nil, http.StatusAccepted, http.StatusOK)
	if err != nil {
		return LoginResult{}, err
	}
	if r.status == http.StatusOK {
		return decodeLoginOutcome(r, "", true)
	}
	var pending LoginPending
	if err := r.decode(&pending); err != nil {
		return LoginResult{}, err
	}
	verification, err := parseBrowserURL(pending.VerificationURL, r.target.Scheme == "http")
	unescaped, _ := url.PathUnescape(pending.VerificationURL)
	if pending.Status != "pending" || err != nil || !sameOrigin(r.target, verification) ||
		strings.Contains(pending.VerificationURL, pending.PollSecret) || strings.Contains(unescaped, pending.PollSecret) {
		return LoginResult{}, errors.New("takoform v1: invalid pending login response")
	}
	delay, hasDelay := retryAfter(r.header.Get("Retry-After"), time.Now())
	if !hasDelay {
		delay, _ = retryAfter(strconv.FormatInt(pending.PollIntervalSeconds, 10), time.Now())
	}
	return LoginResult{
		ID: pending.ID, Status: pending.Status, Pending: &pending, ExpiresAt: pending.ExpiresAt,
		RetryAfter: delay, HasRetryAfter: hasDelay,
	}, nil
}

func (c *Client) PollLogin(ctx context.Context, id, pollSecret string) (LoginResult, error) {
	if !identifierPattern.MatchString(id) || pollSecret == "" || !utf8.ValidString(pollSecret) {
		return LoginResult{}, errors.New("takoform v1: invalid login poll request")
	}
	input := struct {
		PollSecret string `json:"pollSecret"`
	}{PollSecret: pollSecret}
	r, err := c.api(ctx, request{method: http.MethodPost, path: "/login/" + id + "/poll", access: public, input: input},
		nil, http.StatusAccepted, http.StatusOK)
	if err != nil {
		return LoginResult{}, err
	}
	return decodeLoginOutcome(r, id, false)
}

func decodeLoginOutcome(r response, id string, initial bool) (LoginResult, error) {
	var outcome struct {
		ID         string           `json:"id" wire:"id"`
		Status     string           `json:"status"`
		ExpiresAt  string           `json:"expiresAt,omitempty" wire:"timestamp"`
		Session    *LoginSession    `json:"session,omitempty"`
		Credential *LoginCredential `json:"credential,omitempty"`
	}
	if err := r.decode(&outcome); err != nil {
		return LoginResult{}, err
	}
	valid := false
	switch outcome.Status {
	case "approved":
		valid = r.status == http.StatusOK && outcome.Session != nil && outcome.Session.Current &&
			outcome.Credential != nil && outcome.ExpiresAt == ""
	case "pending":
		valid = !initial && r.status == http.StatusAccepted && outcome.ExpiresAt != "" &&
			outcome.Session == nil && outcome.Credential == nil
	case "denied", "expired":
		valid = !initial && r.status == http.StatusOK && outcome.ExpiresAt == "" &&
			outcome.Session == nil && outcome.Credential == nil
	}
	if !valid || id != "" && outcome.ID != id {
		return LoginResult{}, errors.New("takoform v1: invalid login outcome")
	}
	delay, hasDelay := retryAfter(r.header.Get("Retry-After"), time.Now())
	return LoginResult{
		ID: outcome.ID, Status: outcome.Status, ExpiresAt: outcome.ExpiresAt,
		Session: outcome.Session, Credential: outcome.Credential,
		RetryAfter: delay, HasRetryAfter: hasDelay,
	}, nil
}

func (c *Client) ListLoginSessions(ctx context.Context, page PageOptions) (Page[LoginSession], error) {
	return listPage[LoginSession](ctx, c, "/login/sessions", protected, page, nil)
}

func (c *Client) RevokeLoginSession(ctx context.Context, id string) error {
	if !identifierPattern.MatchString(id) {
		return errors.New("takoform v1: invalid session ID")
	}
	var result struct {
		Revoked bool `json:"revoked"`
	}
	_, err := c.api(ctx, request{method: http.MethodDelete, path: "/login/sessions/" + id, idempotencyOptional: true},
		&result, http.StatusOK)
	if err != nil {
		return err
	}
	if !result.Revoked {
		return errors.New("takoform v1: session revocation is unconfirmed")
	}
	return nil
}
