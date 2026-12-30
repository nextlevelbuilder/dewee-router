package contract

import (
	"errors"
	"testing"
)

func TestEmbeddingSpaceCompatibility(t *testing.T) {
	base := EmbeddingSpace{
		AdapterFamily:  "openai_compat",
		CanonicalModel: "text-embedding-3-small",
		Dimensions:     1536,
		Metric:         "cosine",
	}
	same := EmbeddingSpace{
		AdapterFamily:  "openai_compat",
		CanonicalModel: "text-embedding-3-small",
		Dimensions:     1536,
		Metric:         "cosine",
	}
	if !base.Compatible(same) {
		t.Fatal("expected identical embedding spaces to be compatible")
	}

	diffDim := same
	diffDim.Dimensions = 768
	if base.Compatible(diffDim) {
		t.Fatal("expected different dimensions to be incompatible")
	}

	diffModel := same
	diffModel.CanonicalModel = "text-embedding-3-large"
	if base.Compatible(diffModel) {
		t.Fatal("expected different canonical models with same dimensions to be incompatible")
	}

	diffMetric := same
	diffMetric.Metric = "dot"
	if base.Compatible(diffMetric) {
		t.Fatal("expected different distance metrics to be incompatible")
	}
}

func TestValidateSystemOneRequest(t *testing.T) {
	valid := SystemOneRequest{
		Model: "jev-1",
		State: "Customer asked for invoice copy",
		Questions: map[string]SystemOneQuestion{
			"needs_reply": {
				Type:         QuestionNoul,
				Instructions: "Should the agent respond?",
				Criteria:     NoulCriteria{True: "Needs reply", False: "No reply"},
			},
			"urgency": {
				Type:         QuestionScore,
				Instructions: "Rate urgency",
				Criteria:     []string{"low", "high"},
			},
			"bucket": {
				Type:         QuestionChoice,
				Instructions: "Pick queue",
				Criteria:     map[string]*string{"billing": nil, "support": nil},
			},
		},
	}
	if err := ValidateSystemOneRequest(valid); err != nil {
		t.Fatalf("expected valid SystemOneRequest, got %v", err)
	}

	cases := []struct {
		name     string
		req      SystemOneRequest
		wantCode ErrorCode
	}{
		{
			name:     "empty state",
			req:      SystemOneRequest{State: "  ", Questions: valid.Questions},
			wantCode: ErrInvalidRequest,
		},
		{
			name: "invalid question id",
			req: SystemOneRequest{
				State: "ok",
				Questions: map[string]SystemOneQuestion{
					"bad id with space": {Type: QuestionNoul, Instructions: "x"},
				},
			},
			wantCode: ErrInvalidRequest,
		},
		{
			name: "degenerate single-level score",
			req: SystemOneRequest{
				State: "ok",
				Questions: map[string]SystemOneQuestion{
					"s": {Type: QuestionScore, Instructions: "rate", Criteria: []string{"only_one"}},
				},
			},
			wantCode: ErrInvalidRequest,
		},
		{
			name: "single-option choice rejected for Clef parity",
			req: SystemOneRequest{
				State: "ok",
				Questions: map[string]SystemOneQuestion{
					"c": {Type: QuestionChoice, Instructions: "pick", Criteria: map[string]*string{"only": nil}},
				},
			},
			wantCode: ErrInvalidRequest,
		},
		{
			name: "unsupported question type",
			req: SystemOneRequest{
				State: "ok",
				Questions: map[string]SystemOneQuestion{
					"q": {Type: QuestionType("rank"), Instructions: "rank"},
				},
			},
			wantCode: ErrCapabilityUnsupported,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSystemOneRequest(tc.req)
			var te *TypedError
			if !errors.As(err, &te) {
				t.Fatalf("expected TypedError, got %v", err)
			}
			if te.Code != tc.wantCode {
				t.Fatalf("got code %q, want %q", te.Code, tc.wantCode)
			}
		})
	}
}

func TestTypedErrorFallbackAndUnknownSemantics(t *testing.T) {
	if (&TypedError{Code: ErrPrivacyBlocked}).AllowsFallback() {
		t.Fatal("privacy_blocked must never allow fallback")
	}
	if (&TypedError{Code: ErrEgressDenied}).AllowsFallback() {
		t.Fatal("egress_denied must never allow fallback")
	}
	if (&TypedError{Code: ErrUnknownOutcome}).AllowsFallback() {
		t.Fatal("unknown_outcome must never allow fallback")
	}
	if (&TypedError{Code: ErrTimeout}).AllowsFallback() {
		t.Fatal("timeout must never allow fallback")
	}
	if (&TypedError{Code: ErrRateLimited, PartialOutput: true}).AllowsFallback() {
		t.Fatal("partial streaming output must never allow fallback")
	}
	if (&TypedError{Code: ErrRateLimited}).AllowsFallback() {
		t.Fatal("account rate limit must stop")
	}
	if (&TypedError{Code: ErrRateLimited, ProviderLimited: true, DoNotRetry: true}).AllowsFallback() {
		t.Fatal("explicit no-retry directive must override provider attribution")
	}
	if !(&TypedError{Code: ErrRateLimited, ProviderLimited: true}).AllowsFallback() {
		t.Fatal("pre-execution rate_limited refusal should allow fallback")
	}
	if !(&TypedError{Code: ErrUpstreamRefused}).AllowsFallback() {
		t.Fatal("pre-execution upstream_refused should allow fallback")
	}
}
