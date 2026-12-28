package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

const (
	maxCustomBodyFields = 32
	maxCustomBodyBytes  = 64 << 10
)

func normalizeTokenField(field string) string {
	field = strings.ToLower(strings.TrimSpace(field))
	if field == "auto" {
		return ""
	}
	return field
}

// ValidateModelOverrides is shared by the editor and API mutation boundary.
func ValidateModelOverrides(model ModelConfig) error {
	if model.AuthType == authChatGPTOAuth {
		return nil
	}
	return validateRequestOverrides(model.APIFormat, model.TokenField, model.CustomBody)
}

func validateRequestOverrides(format, field string, body map[string]json.RawMessage) error {
	switch normalizeTokenField(field) {
	case "":
	case tokenParamMaxTokens, tokenParamMaxCompletionTokens:
		if normalizeAPIFormat(format) != apiFormatOpenAIChat {
			return errors.New("output token field override requires Chat Completions")
		}
	case "omit":
		if normalizeAPIFormat(format) == apiFormatAnthropicMessages {
			return errors.New("Anthropic Messages requires max_tokens")
		}
	default:
		return errors.New("invalid output token field override")
	}
	return validateCustomBody(body)
}

func validateCustomBody(body map[string]json.RawMessage) error {
	if len(body) > maxCustomBodyFields {
		return errors.New("custom request body: too many fields")
	}
	size := 0
	for key, value := range body {
		if key == "" || key != strings.TrimSpace(key) {
			return errors.New("custom request body: invalid field name")
		}
		switch strings.ToLower(key) {
		case "model", "messages", "input", "instructions", "system", "tools", "stream", "previous_response_id", "conversation", "max_tokens", "max_completion_tokens", "max_output_tokens":
			return fmt.Errorf("custom request body: field %q is managed by Ally", key)
		}
		if !json.Valid(value) {
			return errors.New("custom request body: invalid JSON value")
		}
		size += len(key) + len(value)
		if size > maxCustomBodyBytes {
			return errors.New("custom request body: limit is 64 KiB")
		}
	}
	return nil
}

func cloneCustomBody(body map[string]json.RawMessage) map[string]json.RawMessage {
	if body == nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(body))
	for k, v := range body {
		out[k] = bytes.Clone(v)
	}
	return out
}

func customBodyNames(body map[string]json.RawMessage) []string {
	if len(body) == 0 {
		return nil
	}
	out := make([]string, 0, len(body))
	for k := range body {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// applyCustomModelBody is a top-level JSON field overlay. RawMessage preserves
// numeric precision and nested JSON as supplied; null removes the field.
func applyCustomModelBody(payload []byte, overrides map[string]json.RawMessage) ([]byte, error) {
	if len(overrides) == 0 {
		return payload, nil
	}
	if err := validateCustomBody(overrides); err != nil {
		return nil, err
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(payload, &body); err != nil || body == nil {
		return nil, errors.New("custom request body: expected a JSON object")
	}
	for key, value := range overrides {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(body, key)
		} else {
			body[key] = value
		}
	}
	return json.Marshal(body)
}

// Only manually customized requests take this path. The transport sees the
// final body after provider-specific automatic rewrites, and restores replayability.
type modelBodyOverrideTransport struct {
	base      http.RoundTripper
	overrides map[string]json.RawMessage
}

func withModelBodyOverrides(base http.RoundTripper, overrides map[string]json.RawMessage) http.RoundTripper {
	if len(overrides) == 0 {
		return base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return &modelBodyOverrideTransport{base: base, overrides: overrides}
}

func (t *modelBodyOverrideTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.Body == nil {
		return t.base.RoundTrip(req)
	}
	payload, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	payload, err = applyCustomModelBody(payload, t.overrides)
	if err != nil {
		return nil, err
	}
	wire := req.Clone(req.Context())
	wire.Body = io.NopCloser(bytes.NewReader(payload))
	wire.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
	wire.ContentLength = int64(len(payload))
	wire.Header.Del("Content-Length")
	return t.base.RoundTrip(wire)
}
