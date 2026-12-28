package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	DefaultMaxBodyBytes = 64 << 10
	// DefaultMCPProtocolVersion is what a request without the
	// MCP-Protocol-Version header speaks.
	DefaultMCPProtocolVersion = "2025-03-26"
	mcpToolCall               = "tools/call"
)

var ErrInvalidMCP = errors.New("invalid MCP message")

// mcpCoreMethods are what allow_all_known_mcp_methods permits. tools/call
// always needs a rule.
var mcpCoreMethods = []string{
	"initialize", "ping", "notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed",
	"tools/list", "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get", "completion/complete",
	"logging/setLevel", "server/discover",
}

// mcpCall is a request or notification of an MCP message.
type mcpCall struct {
	method string
	tool   string // tools/call; "" when it names none
}

// parseMCP returns the calls of an MCP message (one object or a batch); the
// client's responses are left out. Keys a server could read differently
// (duplicates, other case) are refused.
func parseMCP(body []byte, maxBytes uint32) ([]mcpCall, error) {
	fail := func(format string, args ...any) ([]mcpCall, error) {
		return nil, fmt.Errorf("%w: "+format, append([]any{ErrInvalidMCP}, args...)...)
	}
	if err := checkJSON(body, maxBytes); err != nil {
		return fail("%v", err)
	}
	items := []json.RawMessage{body}
	if bytes.TrimSpace(body)[0] == '[' {
		if err := json.Unmarshal(body, &items); err != nil || len(items) == 0 {
			return fail("bad batch")
		}
	}
	var calls []mcpCall
	for _, item := range items {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(item, &obj); err != nil || obj == nil {
			return fail("not an object")
		}
		if err := rejectAliases(obj, "jsonrpc", "id", "method", "params", "result", "error"); err != nil {
			return fail("%v", err)
		}
		if string(obj["jsonrpc"]) != `"2.0"` {
			return fail("not JSON-RPC 2.0")
		}
		rawMethod, ok := obj["method"]
		if !ok {
			_, result := obj["result"]
			_, rpcErr := obj["error"]
			if _, id := obj["id"]; !id || result == rpcErr {
				return fail("neither a call nor a response")
			}
			continue
		}
		var c mcpCall
		if err := json.Unmarshal(rawMethod, &c.method); err != nil || c.method == "" {
			return fail("bad method")
		}
		if c.method == mcpToolCall {
			var params map[string]json.RawMessage
			if err := json.Unmarshal(obj["params"], &params); err != nil {
				return fail("tools/call without params")
			}
			if err := rejectAliases(params, "name"); err != nil {
				return fail("%v", err)
			}
			if err := json.Unmarshal(params["name"], &c.tool); err != nil || c.tool == "" {
				return fail("tools/call without a tool's name")
			}
		}
		calls = append(calls, c)
	}
	return calls, nil
}

// rejectAliases refuses keys that differ from a protocol field only in case: a
// Go server's encoding/json would read them as that field.
func rejectAliases(obj map[string]json.RawMessage, fields ...string) error {
	for k := range obj {
		if slices.ContainsFunc(fields, func(f string) bool { return k != f && strings.EqualFold(k, f) }) {
			return fmt.Errorf("key %q is an alias of a protocol field", k)
		}
	}
	return nil
}

// checkJSON accepts one UTF-8 JSON value within the limit (0: the default)
// whose objects have no duplicate keys.
func checkJSON(data []byte, maxBytes uint32) error {
	if maxBytes == 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	if len(data) > int(maxBytes) {
		return fmt.Errorf("body exceeds %d bytes", maxBytes)
	}
	if !utf8.Valid(data) {
		return errors.New("not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := checkKeys(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

func checkKeys(dec *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("JSON nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			if seen[key.(string)] {
				return fmt.Errorf("duplicate key %q", key)
			}
			seen[key.(string)] = true
		}
		if err := checkKeys(dec, depth+1); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// validMCPToolName is strict_tool_names.
func validMCPToolName(name string) bool {
	return name != "" && len(name) <= 128 && !strings.ContainsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.:", r))
	})
}
