package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strings"
)

var ErrInvalidGraphQL = errors.New("invalid GraphQL request")

// graphQLOperations returns the types ("query", "mutation", "subscription") of
// every operation in a request's document, whichever operationName picks: the
// policy has to allow them all. Persisted queries have no document and fail.
func graphQLOperations(method string, contentType []string, rawQuery string, body []byte, maxBody uint32) ([]string, error) {
	fail := func(format string, args ...any) ([]string, error) {
		return nil, fmt.Errorf("%w: "+format, append([]any{ErrInvalidGraphQL}, args...)...)
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return fail("%v", err)
	}
	var doc string
	urlDocs := 0
	for k, v := range vals {
		if strings.EqualFold(k, "query") {
			urlDocs += len(v)
			doc = v[0]
		}
	}
	if method == "GET" {
		if urlDocs != 1 {
			return fail("one query parameter is required")
		}
	} else {
		if urlDocs != 0 {
			return fail("a document in the URL of a %s", method)
		}
		// Another type would have the server read other fields from the same bytes.
		if len(contentType) != 1 {
			return fail("one Content-Type is required")
		}
		ct, params, err := mime.ParseMediaType(contentType[0])
		if err != nil || ct != "application/json" || params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") {
			return fail("Content-Type must be UTF-8 JSON")
		}
		if err := checkJSON(body, maxBody); err != nil {
			return fail("%v", err)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(body, &env); err != nil {
			return fail("%v", err)
		}
		if err := rejectAliases(env, "query"); err != nil {
			return fail("%v", err)
		}
		if err := json.Unmarshal(env["query"], &doc); err != nil {
			return fail("no query")
		}
	}
	ops, err := operationTypes(doc)
	if err != nil {
		return fail("%v", err)
	}
	return ops, nil
}

// operationTypes reads a document's top-level definitions and skips what is in
// their brackets.
func operationTypes(doc string) ([]string, error) {
	lx := &gqlLexer{s: doc}
	var ops []string
	for {
		tok, err := lx.nextToken()
		if err != nil {
			return nil, err
		}
		switch tok {
		case "":
			if len(ops) == 0 {
				return nil, errors.New("no operation")
			}
			return ops, nil
		case "{":
			ops = append(ops, "query")
			if err := lx.skipBalanced("{", "}"); err != nil {
				return nil, err
			}
			continue
		case "query", "mutation", "subscription":
			ops = append(ops, tok)
		case "fragment":
		default:
			return nil, fmt.Errorf("unexpected %q", tok)
		}
		// The name, variables and directives, up to the selection set.
		for tok != "{" {
			if tok, err = lx.nextToken(); err != nil {
				return nil, err
			}
			switch {
			case tok == "(":
				err = lx.skipBalanced("(", ")")
			case tok == "{":
				err = lx.skipBalanced("{", "}")
			case tok != "@" && !isGQLIdent(tok):
				err = fmt.Errorf("unexpected %q", tok)
			}
			if err != nil {
				return nil, err
			}
		}
	}
}

type gqlLexer struct {
	s string
	i int
}

func (l *gqlLexer) skipTrivia() {
	for l.i < len(l.s) {
		c := l.s[l.i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' {
			l.i++
			continue
		}
		// UTF-8 BOM
		if strings.HasPrefix(l.s[l.i:], "\xef\xbb\xbf") {
			l.i += 3
			continue
		}
		if c == '#' {
			for l.i < len(l.s) && l.s[l.i] != '\n' && l.s[l.i] != '\r' {
				l.i++
			}
			continue
		}
		break
	}
}

func (l *gqlLexer) nextToken() (string, error) {
	l.skipTrivia()
	if l.i >= len(l.s) {
		return "", nil
	}
	c := l.s[l.i]
	if strings.HasPrefix(l.s[l.i:], "...") {
		l.i += 3
		return "...", nil
	}
	switch c {
	case '{', '}', '(', ')', '[', ']', ':', '=', '@', '$', '!', '|', '&':
		l.i++
		return string(c), nil
	case '"':
		if strings.HasPrefix(l.s[l.i:], `"""`) {
			l.i += 3
			for l.i < len(l.s) {
				if strings.HasPrefix(l.s[l.i:], `\"""`) {
					l.i += 4
					continue
				}
				if strings.HasPrefix(l.s[l.i:], `"""`) {
					l.i += 3
					return `""`, nil
				}
				l.i++
			}
			return "", errors.New("unterminated block string")
		}
		l.i++
		for l.i < len(l.s) {
			if l.s[l.i] == '\\' {
				l.i += 2
				continue
			}
			if l.s[l.i] == '"' {
				l.i++
				return `""`, nil
			}
			if l.s[l.i] == '\n' || l.s[l.i] == '\r' {
				return "", errors.New("unterminated string")
			}
			l.i++
		}
		return "", errors.New("unterminated string")
	}
	start := l.i
	number := c == '-' || c >= '0' && c <= '9'
	for l.i < len(l.s) && !strings.HasPrefix(l.s[l.i:], "...") {
		ch := l.s[l.i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || number && (ch == '-' || ch == '+' || ch == '.') {
			l.i++
			continue
		}
		break
	}
	if l.i == start {
		return "", fmt.Errorf("unexpected character %q", c)
	}
	return l.s[start:l.i], nil
}

func (l *gqlLexer) skipBalanced(open, closeTok string) error {
	depth := 1
	for depth > 0 {
		tok, err := l.nextToken()
		if err != nil {
			return err
		}
		if tok == "" {
			return fmt.Errorf("unclosed %s", open)
		}
		switch tok {
		case open:
			depth++
		case closeTok:
			depth--
		}
	}
	return nil
}

func isGQLIdent(s string) bool {
	if s == "" {
		return false
	}
	c := s[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return false
		}
	}
	return true
}
