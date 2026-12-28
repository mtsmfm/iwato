package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

var ErrInvalidJSONRPC = errors.New("invalid JSON-RPC / MCP payload")

// MCPCoreMethods are the methods an MCP endpoint permits with
// allow_all_known_mcp_methods. tools/call always needs a rule.
var MCPCoreMethods = map[string]bool{
	"initialize":                       true,
	"ping":                             true,
	"notifications/initialized":        true,
	"notifications/cancelled":          true,
	"notifications/progress":           true,
	"notifications/roots/list_changed": true,
	"tools/list":                       true,
	"resources/list":                   true,
	"resources/templates/list":         true,
	"resources/read":                   true,
	"prompts/list":                     true,
	"prompts/get":                      true,
	"completion/complete":              true,
	"logging/setLevel":                 true,
	"server/discover":                  true,
}

// mcpParamFields are the top-level params of MCP requests a rule may match.
var mcpParamFields = []string{"name", "arguments", "uri", "cursor", "level", "ref", "argument", "protocolVersion", "capabilities", "clientInfo", "_meta"}

// DefaultMCPProtocolVersion is assumed when an HTTP MCP request omits the
// MCP-Protocol-Version header.
const DefaultMCPProtocolVersion = "2025-03-26"

// JSONRPCCall represents one parsed JSON-RPC 2.0 request, notification, or
// client response item.
type JSONRPCCall struct {
	IsResponse bool
	Method     string
	Params     map[string]string // top-level scalar string/number/bool params (e.g. "name" for tools/call)

	Unreadable       map[string]bool // params that are objects, arrays or null
	ParamsUnreadable bool            // params is not an object
}

// ParseJSONRPCPayload validates a JSON-RPC 2.0 HTTP body (single object or
// non-empty batch array), rejecting duplicate JSON keys at any object nesting
// level so proxy and upstream parsers cannot disagree on method or tool names.
func ParseJSONRPCPayload(body []byte, maxBytes uint32) ([]JSONRPCCall, error) {
	limit := int(maxBytes)
	if limit <= 0 {
		limit = DefaultMaxBodyBytes
	}
	if len(body) > limit {
		return nil, fmt.Errorf("%w: body exceeds %d bytes", ErrInvalidJSONRPC, limit)
	}
	if !utf8.Valid(body) {
		return nil, fmt.Errorf("%w: body is not valid UTF-8", ErrInvalidJSONRPC)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty body", ErrInvalidJSONRPC)
	}
	if err := rejectDuplicateJSONKeys(trimmed); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidJSONRPC, err)
	}

	var rawItems []json.RawMessage
	if trimmed[0] == '[' {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if err := dec.Decode(&rawItems); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidJSONRPC, err)
		}
		var extra any
		if dec.Decode(&extra) == nil {
			return nil, fmt.Errorf("%w: trailing JSON tokens", ErrInvalidJSONRPC)
		}
		if len(rawItems) == 0 {
			return nil, fmt.Errorf("%w: empty batch array", ErrInvalidJSONRPC)
		}
	} else if trimmed[0] == '{' {
		var single json.RawMessage
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if err := dec.Decode(&single); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidJSONRPC, err)
		}
		var extra any
		if dec.Decode(&extra) == nil {
			return nil, fmt.Errorf("%w: trailing JSON tokens", ErrInvalidJSONRPC)
		}
		rawItems = []json.RawMessage{single}
	} else {
		return nil, fmt.Errorf("%w: expected JSON object or array", ErrInvalidJSONRPC)
	}

	calls := make([]JSONRPCCall, 0, len(rawItems))
	for i, item := range rawItems {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(item, &obj); err != nil {
			return nil, fmt.Errorf("%w: item %d is not a JSON object", ErrInvalidJSONRPC, i)
		}
		if err := rejectAliases(obj, "jsonrpc", "id", "method", "params", "result", "error"); err != nil {
			return nil, fmt.Errorf("%w: item %d: %v", ErrInvalidJSONRPC, i, err)
		}
		var ver string
		if rawVer, ok := obj["jsonrpc"]; !ok || json.Unmarshal(rawVer, &ver) != nil || ver != "2.0" {
			return nil, fmt.Errorf("%w: item %d missing jsonrpc 2.0", ErrInvalidJSONRPC, i)
		}
		rawMethod, hasMethod := obj["method"]
		if !hasMethod {
			_, hasResult := obj["result"]
			_, hasError := obj["error"]
			_, hasID := obj["id"]
			if hasID && (hasResult != hasError) {
				calls = append(calls, JSONRPCCall{IsResponse: true})
				continue
			}
			return nil, fmt.Errorf("%w: item %d missing method", ErrInvalidJSONRPC, i)
		}
		var method string
		if err := json.Unmarshal(rawMethod, &method); err != nil || strings.TrimSpace(method) == "" {
			return nil, fmt.Errorf("%w: item %d invalid method", ErrInvalidJSONRPC, i)
		}
		call := JSONRPCCall{Method: method, Params: map[string]string{}, Unreadable: map[string]bool{}}
		if rawParams, ok := obj["params"]; ok && len(bytes.TrimSpace(rawParams)) > 0 && string(bytes.TrimSpace(rawParams)) != "null" {
			var pmap map[string]json.RawMessage
			if err := json.Unmarshal(rawParams, &pmap); err == nil {
				if err := rejectAliases(pmap, mcpParamFields...); err != nil {
					return nil, fmt.Errorf("%w: item %d: %v", ErrInvalidJSONRPC, i, err)
				}
				for k, rv := range pmap {
					if s, ok := jsonScalarToString(rv); ok {
						call.Params[k] = s
					} else {
						call.Unreadable[k] = true
					}
				}
			} else {
				call.ParamsUnreadable = true
			}
		}
		calls = append(calls, call)
	}
	return calls, nil
}

// rejectAliases refuses keys that differ from a protocol field only in case: a
// Go server's encoding/json would read them as that field.
func rejectAliases(obj map[string]json.RawMessage, fields ...string) error {
	for k := range obj {
		for _, f := range fields {
			if k != f && strings.EqualFold(k, f) {
				return fmt.Errorf("key %q is an alias of %q", k, f)
			}
		}
	}
	return nil
}

func jsonScalarToString(raw json.RawMessage) (string, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return "", false
	}
	switch t[0] {
	case '"':
		var s string
		if json.Unmarshal(t, &s) == nil {
			return s, true
		}
	case 't', 'f':
		var b bool
		if json.Unmarshal(t, &b) == nil {
			if b {
				return "true", true
			}
			return "false", true
		}
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		dec := json.NewDecoder(bytes.NewReader(t))
		dec.UseNumber()
		if dec.Decode(&n) == nil {
			return n.String(), true
		}
	}
	return "", false
}

// IsValidStrictMCPToolName checks MCP tool names under strict_tool_names:
// printable ASCII identifier characters without whitespace, slashes, or control bytes.
func IsValidStrictMCPToolName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' || c == ':' {
			continue
		}
		return false
	}
	return true
}

func rejectDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	type frame struct {
		isObj    bool
		expectK  bool
		seenKeys map[string]bool
	}
	var stack []frame
	const maxDepth = 64

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		// Record key if top of stack is an object awaiting a key.
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.isObj && top.expectK {
				if d, ok := tok.(json.Delim); ok && d == '}' {
					stack = stack[:len(stack)-1]
					if len(stack) > 0 && stack[len(stack)-1].isObj {
						stack[len(stack)-1].expectK = true
					}
					continue
				}
				key, ok := tok.(string)
				if !ok {
					return errors.New("expected object key")
				}
				if top.seenKeys[key] {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				top.seenKeys[key] = true
				top.expectK = false
				continue
			}
		}

		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				if len(stack) >= maxDepth {
					return errors.New("JSON nesting depth exceeded")
				}
				stack = append(stack, frame{isObj: true, expectK: true, seenKeys: map[string]bool{}})
			case '[':
				if len(stack) >= maxDepth {
					return errors.New("JSON nesting depth exceeded")
				}
				stack = append(stack, frame{isObj: false})
			case '}', ']':
				if len(stack) == 0 {
					return errors.New("unexpected closing delimiter")
				}
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectK = true
				}
			}
			continue
		}

		// Scalar value completed; if parent is an object, next token is a key or '}'.
		if len(stack) > 0 && stack[len(stack)-1].isObj {
			stack[len(stack)-1].expectK = true
		}
	}
}
