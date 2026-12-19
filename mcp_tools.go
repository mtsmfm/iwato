package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Reading an MCP server's tools once, with the access token Iwato.exe has
// for a moment after connecting (ADR 0036): initialize, then tools/list
// page by page, over Streamable HTTP (a JSON answer or an SSE stream). The
// tools whose annotations say readOnlyHint become the provider's initial
// rule (mcp_servers.go); the rest take a proposal.

// mcpTool is a tool's name and whether the server marks it read-only.
type mcpTool struct {
	Name     string
	ReadOnly bool
}

// mcpToolName is OpenShell's tool name check (strict_tool_names): a rule
// can name only such tools.
var mcpToolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

const (
	mcpClientVersion = "2025-06-18"
	maxMCPBody       = 4 << 20
	maxMCPPages      = 50
	maxMCPTools      = 2000
)

type mcpSession struct {
	client  *http.Client
	url     string
	token   string
	session string
	version string
	next    int
}

func (a *mcpOAuth) Tools(ctx context.Context, url, accessToken string) ([]mcpTool, error) {
	s := &mcpSession{client: a.client(), url: url, token: accessToken}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := s.call(ctx, "initialize", map[string]any{"protocolVersion": mcpClientVersion, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "Iwato", "version": "1"}}, &init); err != nil {
		return nil, err
	}
	s.version = init.ProtocolVersion
	defer s.close()
	if err := s.notify(ctx, "notifications/initialized"); err != nil {
		return nil, err
	}
	var tools []mcpTool
	cursor := ""
	for range maxMCPPages {
		var page struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations struct {
					ReadOnlyHint bool `json:"readOnlyHint"`
				} `json:"annotations"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := s.call(ctx, "tools/list", params, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Tools {
			if len(tools) < maxMCPTools {
				tools = append(tools, mcpTool{Name: t.Name, ReadOnly: t.Annotations.ReadOnlyHint})
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return tools, nil
		}
		cursor = page.NextCursor
	}
	return tools, nil
}

func (s *mcpSession) request(ctx context.Context, method string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.session != "" {
		req.Header.Set("Mcp-Session-Id", s.session)
	}
	if s.version != "" {
		req.Header.Set("MCP-Protocol-Version", s.version)
	}
	return req, nil
}

// call sends one request and decodes its result. Errors name the method
// and the HTTP status or JSON-RPC error code only.
func (s *mcpSession) call(ctx context.Context, method string, params any, result any) error {
	s.next++
	id := s.next
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	req, err := s.request(ctx, http.MethodPost, body)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" && s.session == "" {
		s.session = sid
	}
	msg, err := readMCPResponse(resp, id)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if msg.Error != nil {
		return fmt.Errorf("%s: JSON-RPC error %d", method, msg.Error.Code)
	}
	if err := json.Unmarshal(msg.Result, result); err != nil {
		return fmt.Errorf("%s: invalid result", method)
	}
	return nil
}

func (s *mcpSession) notify(ctx context.Context, method string) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	req, err := s.request(ctx, http.MethodPost, body)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	return nil
}

// close ends the session (best effort: a server may not support it).
func (s *mcpSession) close() {
	if s.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if req, err := s.request(ctx, http.MethodDelete, nil); err == nil {
		if resp, err := s.client.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

type jsonRPCMessage struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code int `json:"code"`
	} `json:"error"`
}

// readMCPResponse is the answer to request id: the JSON body, or the
// message with that id in an SSE stream (the server's own requests and
// notifications before it are skipped).
func readMCPResponse(resp *http.Response, id int) (jsonRPCMessage, error) {
	want := []byte(fmt.Sprint(id))
	body := io.LimitReader(resp.Body, maxMCPBody)
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if ct != "text/event-stream" {
		var m jsonRPCMessage
		if err := json.NewDecoder(body).Decode(&m); err != nil || !bytes.Equal(m.ID, want) {
			return jsonRPCMessage{}, errors.New("invalid JSON-RPC answer")
		}
		return m, nil
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), maxMCPBody)
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
			continue
		}
		if line != "" || len(data) == 0 {
			continue
		}
		var m jsonRPCMessage
		if json.Unmarshal([]byte(strings.Join(data, "\n")), &m) == nil && bytes.Equal(m.ID, want) {
			return m, nil
		}
		data = nil
	}
	if len(data) > 0 {
		var m jsonRPCMessage
		if json.Unmarshal([]byte(strings.Join(data, "\n")), &m) == nil && bytes.Equal(m.ID, want) {
			return m, nil
		}
	}
	return jsonRPCMessage{}, errors.New("the event stream ended without the answer")
}
