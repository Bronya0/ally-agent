// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

type chatStreamChunk struct {
	openai.ChatCompletionStreamResponse
	Error json.RawMessage `json:"error"`
}

// Some gateways include an error alongside a normal choice and its
// finish_reason. The SDK only intercepts payloads starting with {"error":.
func chatStreamErrorFromChunk(raw json.RawMessage) error {
	if len(raw) == 0 || bytes.Equal(raw, jsonNullBytes) {
		return nil
	}
	var payload struct {
		Code     any    `json:"code"`
		Message  any    `json:"message"`
		Param    string `json:"param"`
		Type     string `json:"type"`
		Metadata struct {
			ErrorType string `json:"error_type"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		// Some relays send a plain string instead of an object.
		var text string
		if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
			return newChatStreamError(&openai.APIError{Message: text}, nil)
		}
		return nil
	}
	var message string
	switch value := payload.Message.(type) {
	case string:
		message = value
	case []any: // community SDK also accepts arrays of validation messages
		parts := make([]string, 0, len(value))
		for _, part := range value {
			if text, ok := part.(string); ok {
				parts = append(parts, text)
			}
		}
		message = strings.Join(parts, ", ")
	}
	kind := payload.Type
	if payload.Metadata.ErrorType != "" {
		kind = payload.Metadata.ErrorType
	}
	if chatStreamErrorCode(payload.Code) == "" && strings.TrimSpace(message) == "" && kind == "" && payload.Param == "" {
		return nil // null, empty string and empty objects may be relay placeholders
	}
	return newChatStreamError(&openai.APIError{Code: payload.Code, Message: message, Type: kind, Param: &payload.Param}, nil)
}

func chatStreamErrorCode(value any) string {
	switch code := value.(type) {
	case string:
		return strings.TrimSpace(code)
	case int:
		return strconv.Itoa(code)
	case float64:
		return strconv.FormatFloat(code, 'f', -1, 64)
	default:
		return ""
	}
}

func newChatStreamError(apiErr *openai.APIError, cause error) error {
	code := chatStreamErrorCode(apiErr.Code)
	status, _ := strconv.Atoi(code)
	message := apiErr.Message
	if code == "" {
		code = apiErr.Type
	} else if apiErr.Type != "" && apiErr.Type != code {
		message = apiErr.Type + ": " + message
	}
	var param string
	if apiErr.Param != nil {
		param = *apiErr.Param
	}
	if cause == nil {
		cause = apiErr
	}
	var err error = &providerRequestError{
		inner: cause,
		msg:   "OpenAI-compatible Chat stream error: " + responsesErrorText(code, message, param),
	}
	// The HTTP transport is already 200, but gateways such as OpenRouter
	// report a logical HTTP error status in error.code after the stream opens.
	if status >= 400 && status <= 599 {
		err = &responseHTTPError{inner: err, status: status}
	}
	return err
}

// chatSSEFramingTransport preserves the SDK's usual one-JSON-payload-per-line
// behavior, including gateways that omit blank separators. Only an incomplete
// JSON object on a data line takes the multiline SSE fallback. It runs outside
// chatRequestRewriteTransport so the same watcher still sees the original body
// and the completed-stream tail retains the original connection-reuse behavior.
type chatSSEFramingTransport struct{ base http.RoundTripper }

func (t chatSSEFramingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil && resp != nil && resp.Body != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 &&
		strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		resp.Body = &chatSSEFramingBody{ReadCloser: resp.Body, input: bufio.NewReader(resp.Body)}
	}
	return resp, err
}

const maxChatSSEFrameBytes = 32 << 20

type chatSSEFramingBody struct {
	io.ReadCloser
	input   *bufio.Reader
	pending []byte
	err     error
}

func (b *chatSSEFramingBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(b.pending) == 0 && b.err == nil {
		b.pending, b.err = b.nextLine()
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	if n == 0 {
		return 0, b.err
	}
	return n, nil
}

func (b *chatSSEFramingBody) readLine() ([]byte, error) {
	part, err := b.input.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return part, err
	}
	line := append([]byte(nil), part...)
	for err == bufio.ErrBufferFull {
		part, err = b.input.ReadSlice('\n')
		if len(part) > maxChatSSEFrameBytes-len(line) {
			return nil, wrapLLMStreamEventDecode(errors.New("Chat SSE line exceeds size limit"))
		}
		line = append(line, part...)
	}
	return line, err
}

func chatSSEData(line []byte) ([]byte, bool) {
	data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
	return bytes.TrimSpace(data), ok
}

func (b *chatSSEFramingBody) nextLine() ([]byte, error) {
	line, err := b.readLine()
	// The SDK drops bytes returned together with EOF. Preserve a complete
	// final data object without a newline (finish, usage or error), but do
	// not invent a terminator or turn a partial object into success.
	if errors.Is(err, io.EOF) && len(line) > 0 {
		if data, ok := chatSSEData(line); ok && len(data) > 0 && data[0] == '{' && json.Valid(data) {
			return chatSDKDataLine(append(line, '\n'), data), err
		}
	}
	if err != nil {
		return line, err
	}
	payload, ok := chatSSEData(line)
	if !ok || len(payload) == 0 || payload[0] != '{' {
		return line, nil
	}
	if json.Valid(payload) {
		return chatSDKDataLine(line, payload), nil
	}
	var probe json.RawMessage
	if err := json.Unmarshal(payload, &probe); !isIncompleteStreamJSON(err) {
		return line, nil // keep the normal SDK/decoder error path for malformed JSON
	}

	event := append([]byte(nil), payload...)
	for {
		line, err = b.readLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, wrapLLMStreamEventDecode(errors.New("Chat SSE multiline event ended before its separator"))
			}
			return nil, wrapLLMStreamEventDecode(fmt.Errorf("read chat SSE multiline event: %w", err))
		}
		if len(bytes.TrimSpace(line)) == 0 {
			var compact bytes.Buffer
			compact.WriteString("data: ")
			if err := json.Compact(&compact, event); err != nil {
				return nil, wrapLLMStreamEventDecode(fmt.Errorf("decode chat stream event: %w", err))
			}
			compact.WriteString("\n\n")
			line := compact.Bytes()
			payload, _ := chatSSEData(line)
			return chatSDKDataLine(line, payload), nil
		}
		if data, ok := chatSSEData(line); ok {
			if len(data)+1 > maxChatSSEFrameBytes-len(event) {
				return nil, wrapLLMStreamEventDecode(errors.New("Chat SSE event exceeds size limit"))
			}
			event = append(event, '\n')
			event = append(event, data...)
		}
	}
}

// Keep complete JSON lines on the SDK's raw-data path even when error is the
// first key. Its raw reader otherwise consumes these lines with a prefix match,
// conflating error:null with a failure and hiding codes that omit a message.
// JSON significance is unchanged; only one whitespace byte is inserted.
func chatSDKDataLine(line, payload []byte) []byte {
	if !bytes.HasPrefix(payload, []byte(`{"error":`)) {
		return line
	}
	normalized := append([]byte("data: { "), payload[1:]...)
	normalized = append(normalized, '\n')
	if bytes.HasSuffix(line, []byte("\n\n")) {
		normalized = append(normalized, '\n')
	}
	return normalized
}
