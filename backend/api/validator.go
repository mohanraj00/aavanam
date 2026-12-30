package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// DefaultValidatorDeadline is the deadline of a validator with no configured value (PUB-RCP-4).
const DefaultValidatorDeadline = 10 * time.Second

// answerLimit is the largest answer of a validator that the service reads.
const answerLimit = 1 << 16

// HTTPValidator returns the validator of one acceptance policy that asks an HTTP address of the host
// application (PUB-RCP-1). The address is service configuration. The request is a POST with one JSON object:
// `policy`, `candidate`, `receipt` and `activation`, which is null if the request of `publish` has no
// activation (PUB-RCP-2). The answer has the HTTP status 200 and one JSON object with the field `accepted`,
// true or false.
//
// The validator decides. If it gives no such answer before the deadline, the store has no decision
// (PUB-RCP-4): a failed connection, a different HTTP status, a redirect and a body of a different form are
// each no answer, never an acceptance and never a refusal.
//
// This validator does not know a condition, so `publish` gives `condition_mismatch` for a candidate with a
// condition. HTTPHeadsValidator knows it.
func HTTPValidator(policy, address string, deadline time.Duration) (ops.Validator, error) {
	ask, err := asker(policy, address, deadline)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, candidate, receipt, activation string) ops.Decision {
		decision, _ := ask(ctx, candidate, receipt, activation, nil)
		return decision
	}, nil
}

// HTTPHeadsValidator is HTTPValidator with the condition of a candidate (PUB-RCP-5). For a candidate with a
// condition, the request also has `expected_heads`, an object from a collection name to a reference or null.
// An answer that accepts such a candidate also has `heads`, the heads that the validator read, in the same
// form. An answer with no `heads`, or with null, gives no heads. `heads` of a different form is no answer.
func HTTPHeadsValidator(policy, address string, deadline time.Duration) (ops.HeadsValidator, error) {
	ask, err := asker(policy, address, deadline)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, candidate, receipt, activation string, condition map[string]string) (ops.Decision, map[string]string) {
		decision, answer := ask(ctx, candidate, receipt, activation, condition)
		read, _ := answer.Get("heads")
		switch {
		case read.Kind != jsontext.Null && !ops.IsCondition(read):
			return ops.NoAnswer, nil
		case decision != ops.Accepted || len(read.Obj) == 0:
			return decision, nil
		}
		heads := make(map[string]string, len(read.Obj))
		for _, h := range ops.HeadsOf(read) {
			heads[h.Collection] = h.Head
		}
		return ops.Accepted, heads
	}, nil
}

// question sends one validator call. It returns the decision and, for a decision, the answer object.
type question func(ctx context.Context, candidate, receipt, activation string, condition map[string]string) (ops.Decision, jsontext.Value)

// asker returns the question of a policy at an HTTP address.
func asker(policy, address string, deadline time.Duration) (question, error) {
	target, err := url.Parse(address)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.User != nil {
		return nil, errors.New("the address of a validator is an http or https URL with a host and no user part")
	}
	if deadline <= 0 {
		deadline = DefaultValidatorDeadline
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, candidate, receipt, activation string, condition map[string]string) (ops.Decision, jsontext.Value) {
		reference := jsontext.Value{}
		if activation != "" {
			reference = jsontext.S(activation)
		}
		members := []jsontext.Member{jsontext.M("policy", jsontext.S(policy)), jsontext.M("candidate", jsontext.S(candidate)),
			jsontext.M("receipt", jsontext.S(receipt)), jsontext.M("activation", reference)}
		if len(condition) > 0 {
			var heads []ops.ExpectedHead
			for collection, head := range condition {
				heads = append(heads, ops.ExpectedHead{Collection: collection, Head: head})
			}
			members = append(members, jsontext.M("expected_heads", ops.ConditionValue(heads)))
		}
		body := canon.Canonical(jsontext.O(members...))
		ctx, cancel := context.WithTimeout(ctx, deadline)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
		if err != nil {
			return ops.NoAnswer, jsontext.Value{}
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			return ops.NoAnswer, jsontext.Value{}
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return ops.NoAnswer, jsontext.Value{}
		}
		text, err := io.ReadAll(io.LimitReader(response.Body, answerLimit+1))
		if err != nil || len(text) > answerLimit {
			return ops.NoAnswer, jsontext.Value{}
		}
		answer, formError := jsontext.Parse(text, jsontext.Strict)
		accepted, has := answer.Get("accepted")
		switch {
		case formError != nil || answer.Kind != jsontext.Object || !has || accepted.Kind != jsontext.Bool:
			return ops.NoAnswer, jsontext.Value{}
		case accepted.Bool:
			return ops.Accepted, answer
		}
		return ops.Rejected, answer
	}, nil
}
