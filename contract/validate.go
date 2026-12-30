package contract

import (
	"fmt"
	"regexp"
	"strings"
)

var systemOneQuestionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// MinimumScoreLevels is the minimum number of distinct score levels.
const MinimumScoreLevels = 2

// MinimumChoiceOptions excludes single-option choices.
const MinimumChoiceOptions = 2

// ValidateChatRequest checks structural validity of a chat request before dispatch.
func ValidateChatRequest(req ChatRequest) error {
	if len(req.Messages) == 0 {
		return &TypedError{
			Code:       ErrInvalidRequest,
			HTTPStatus: 400,
			Operation:  OperationChat,
			Message:    "messages must contain at least one message",
		}
	}
	for i, m := range req.Messages {
		if strings.TrimSpace(m.Role) == "" {
			return &TypedError{
				Code:       ErrInvalidRequest,
				HTTPStatus: 400,
				Operation:  OperationChat,
				Message:    fmt.Sprintf("messages[%d].role is required", i),
			}
		}
	}
	return nil
}

// ValidateEmbeddingRequest checks structural validity of an embedding request.
func ValidateEmbeddingRequest(req EmbeddingRequest) error {
	if len(req.Inputs) == 0 {
		return &TypedError{
			Code:       ErrInvalidRequest,
			HTTPStatus: 400,
			Operation:  OperationEmbedding,
			Message:    "inputs must contain at least one text",
		}
	}
	if req.ExpectedSpace != nil {
		if req.ExpectedSpace.Dimensions <= 0 {
			return &TypedError{
				Code:       ErrInvalidRequest,
				HTTPStatus: 400,
				Operation:  OperationEmbedding,
				Message:    "expected_space.dimensions must be positive",
			}
		}
		if strings.TrimSpace(req.ExpectedSpace.CanonicalModel) == "" {
			return &TypedError{
				Code:       ErrInvalidRequest,
				HTTPStatus: 400,
				Operation:  OperationEmbedding,
				Message:    "expected_space.canonical_model is required when expected_space is set",
			}
		}
	}
	return nil
}

// ValidateSystemOneRequest enforces the shared System One contract.
func ValidateSystemOneRequest(req SystemOneRequest) error {
	if strings.TrimSpace(req.State) == "" {
		return &TypedError{
			Code:       ErrInvalidRequest,
			HTTPStatus: 400,
			Operation:  OperationSystemOne,
			Message:    "state must be a non-empty string",
		}
	}
	if len(req.Questions) == 0 {
		return &TypedError{
			Code:       ErrInvalidRequest,
			HTTPStatus: 400,
			Operation:  OperationSystemOne,
			Message:    "questions must contain at least one question",
		}
	}
	for id, q := range req.Questions {
		if !systemOneQuestionIDRe.MatchString(id) {
			return &TypedError{
				Code:       ErrInvalidRequest,
				HTTPStatus: 400,
				Operation:  OperationSystemOne,
				Message:    "question id must be 1 to 64 characters of A-Z, a-z, 0-9, _ or -",
			}
		}
		if err := ValidateSystemOneQuestion(id, q); err != nil {
			return err
		}
	}
	return nil
}

// ValidateSystemOneQuestion checks one typed System One question.
func ValidateSystemOneQuestion(id string, q SystemOneQuestion) error {
	if !validInstructions(q.Instructions) {
		return &TypedError{
			Code:       ErrInvalidRequest,
			HTTPStatus: 400,
			Operation:  OperationSystemOne,
			Message:    fmt.Sprintf("question %q requires non-empty instructions", id),
		}
	}
	switch q.Type {
	case QuestionNoul:
		if q.Criteria == nil {
			return nil
		}
		switch c := q.Criteria.(type) {
		case NoulCriteria:
			if strings.TrimSpace(c.True) == "" || strings.TrimSpace(c.False) == "" {
				return invalidSystemOne(fmt.Sprintf("question %q: noul criteria must describe both true and false cases", id))
			}
		case map[string]any:
			tVal, _ := c["true"].(string)
			fVal, _ := c["false"].(string)
			if strings.TrimSpace(tVal) == "" || strings.TrimSpace(fVal) == "" {
				return invalidSystemOne(fmt.Sprintf("question %q: noul criteria must describe both true and false cases", id))
			}
		default:
			return invalidSystemOne(fmt.Sprintf("question %q: invalid noul criteria shape", id))
		}
	case QuestionChoice:
		switch opts := q.Criteria.(type) {
		case map[string]*string:
			if len(opts) < MinimumChoiceOptions {
				return invalidSystemOne(fmt.Sprintf("question %q: choice criteria needs at least %d options", id, MinimumChoiceOptions))
			}
			for k := range opts {
				if strings.TrimSpace(k) == "" {
					return invalidSystemOne(fmt.Sprintf("question %q: choice option name must be non-empty", id))
				}
			}
		case map[string]any:
			if len(opts) < MinimumChoiceOptions {
				return invalidSystemOne(fmt.Sprintf("question %q: choice criteria needs at least %d options", id, MinimumChoiceOptions))
			}
			for k, v := range opts {
				if strings.TrimSpace(k) == "" {
					return invalidSystemOne(fmt.Sprintf("question %q: choice option name must be non-empty", id))
				}
				if v != nil {
					if _, ok := v.(string); !ok {
						return invalidSystemOne(fmt.Sprintf("question %q: choice option description must be string or null", id))
					}
				}
			}
		default:
			return invalidSystemOne(fmt.Sprintf("question %q: choice criteria must be an object with at least %d options", id, MinimumChoiceOptions))
		}
	case QuestionScore:
		switch levels := q.Criteria.(type) {
		case []string:
			if len(levels) < MinimumScoreLevels {
				return invalidSystemOne(fmt.Sprintf("question %q: score criteria needs at least %d levels", id, MinimumScoreLevels))
			}
			for _, lv := range levels {
				if strings.TrimSpace(lv) == "" {
					return invalidSystemOne(fmt.Sprintf("question %q: score level must be non-empty", id))
				}
			}
		case []any:
			if len(levels) < MinimumScoreLevels {
				return invalidSystemOne(fmt.Sprintf("question %q: score criteria needs at least %d levels", id, MinimumScoreLevels))
			}
			for _, raw := range levels {
				s, ok := raw.(string)
				if !ok || strings.TrimSpace(s) == "" {
					return invalidSystemOne(fmt.Sprintf("question %q: score level must be a non-empty string", id))
				}
			}
		default:
			return invalidSystemOne(fmt.Sprintf("question %q: score criteria must list at least %d non-empty levels", id, MinimumScoreLevels))
		}
	case "":
		return invalidSystemOne(fmt.Sprintf("question %q: type is required", id))
	default:
		return &TypedError{
			Code:       ErrCapabilityUnsupported,
			HTTPStatus: 400,
			Operation:  OperationSystemOne,
			Message:    "unsupported question type, expected noul, choice or score",
		}
	}
	return nil
}

func invalidSystemOne(msg string) error {
	return &TypedError{
		Code:       ErrInvalidRequest,
		HTTPStatus: 400,
		Operation:  OperationSystemOne,
		Message:    msg,
	}
}

func validInstructions(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return false
	}
}
