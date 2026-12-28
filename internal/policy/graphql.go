package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

const DefaultMaxBodyBytes = 64 << 10

var ErrInvalidGraphQL = errors.New("invalid GraphQL request")

// ParsedGraphQLOp represents one executable operation extracted from a GraphQL
// document.
type ParsedGraphQLOp struct {
	Type   string   // "query", "mutation", "subscription"
	Name   string   // "" for anonymous
	Fields []string // top-level selection set field names (not aliases)
}

// ExtractGraphQLOperations parses an HTTP GraphQL request (GET query string,
// application/json body, or application/graphql body) and returns the selected
// operation(s) to evaluate. If operationName is supplied, only the matching
// named operation is returned (failing closed if missing or duplicated).
func ExtractGraphQLOperations(method, contentType, rawQuery string, body []byte, maxBody uint32, persisted map[string]GraphQLOperation, persistedMode string) ([]ParsedGraphQLOp, error) {
	limit := int(maxBody)
	if limit <= 0 {
		limit = DefaultMaxBodyBytes
	}
	if len(body) > limit {
		return nil, fmt.Errorf("%w: body exceeds %d bytes", ErrInvalidGraphQL, limit)
	}

	var docQuery, opName, sha256Hash string
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidGraphQL, err)
	}
	isGet := strings.EqualFold(method, "GET")
	for k, v := range vals {
		// Servers differ in which duplicate wins, and in whether the URL or the body does.
		if (len(v) > 1 || !isGet) && slices.ContainsFunc([]string{"query", "operationName", "extensions"}, func(f string) bool { return strings.EqualFold(f, k) }) {
			return nil, fmt.Errorf("%w: ambiguous URL parameter %q", ErrInvalidGraphQL, k)
		}
	}
	if isGet {
		docQuery = vals.Get("query")
		opName = vals.Get("operationName")
		if ext := vals.Get("extensions"); ext != "" {
			if sha256Hash, err = extractAPQHash([]byte(ext)); err != nil {
				return nil, err
			}
		}
	} else {
		ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
		switch ct {
		case "application/graphql":
			docQuery = string(body)
		default:
			if err := rejectDuplicateJSONKeys(body); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidGraphQL, err)
			}
			var env map[string]json.RawMessage
			if err := json.Unmarshal(body, &env); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidGraphQL, err)
			}
			if err := rejectAliases(env, "query", "operationName", "extensions", "variables"); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidGraphQL, err)
			}
			for k, dst := range map[string]*string{"query": &docQuery, "operationName": &opName} {
				if raw, ok := env[k]; ok {
					if err := json.Unmarshal(raw, dst); err != nil {
						return nil, fmt.Errorf("%w: %s: %v", ErrInvalidGraphQL, k, err)
					}
				}
			}
			if raw := env["extensions"]; len(raw) > 0 {
				if sha256Hash, err = extractAPQHash(raw); err != nil {
					return nil, err
				}
			}
		}
	}

	if strings.TrimSpace(docQuery) == "" {
		if sha256Hash != "" && len(persisted) > 0 && persistedMode != "deny" {
			if pop, ok := persisted[strings.ToLower(sha256Hash)]; ok {
				typ := strings.ToLower(pop.OperationType)
				if typ == "" {
					typ = "query"
				}
				return []ParsedGraphQLOp{{Type: typ, Name: pop.OperationName, Fields: pop.Fields}}, nil
			}
		}
		return nil, fmt.Errorf("%w: empty GraphQL query", ErrInvalidGraphQL)
	}

	ops, err := parseGraphQLDocument(docQuery)
	if err != nil || len(ops) == 0 {
		if err == nil {
			err = errors.New("no executable operations found")
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidGraphQL, err)
	}
	if opName == "" {
		if len(ops) > 1 {
			// GraphQL spec forbids executing multi-operation documents without operationName.
			return nil, fmt.Errorf("%w: multiple operations require operationName", ErrInvalidGraphQL)
		}
		return ops, nil
	}
	var matched []ParsedGraphQLOp
	for _, op := range ops {
		if op.Name == opName {
			matched = append(matched, op)
		}
	}
	if len(matched) != 1 {
		return nil, fmt.Errorf("%w: operationName %q matched %d operations", ErrInvalidGraphQL, opName, len(matched))
	}
	return matched, nil
}

func extractAPQHash(raw []byte) (string, error) {
	bad := func(err error) (string, error) { return "", fmt.Errorf("%w: extensions: %v", ErrInvalidGraphQL, err) }
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return bad(err)
	}
	var ext, pq map[string]json.RawMessage
	if err := json.Unmarshal(raw, &ext); err != nil {
		return bad(err)
	}
	if err := rejectAliases(ext, "persistedQuery"); err != nil {
		return bad(err)
	}
	if len(ext["persistedQuery"]) == 0 {
		return "", nil
	}
	if err := json.Unmarshal(ext["persistedQuery"], &pq); err != nil {
		return bad(err)
	}
	if err := rejectAliases(pq, "sha256Hash"); err != nil {
		return bad(err)
	}
	var hash string
	if len(pq["sha256Hash"]) > 0 {
		if err := json.Unmarshal(pq["sha256Hash"], &hash); err != nil {
			return bad(err)
		}
	}
	return hash, nil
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
	for l.i < len(l.s) {
		ch := l.s[l.i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' || ch == '.' {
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

func parseGraphQLDocument(src string) ([]ParsedGraphQLOp, error) {
	lx := &gqlLexer{s: src}
	var ops []ParsedGraphQLOp
	type fragDef struct {
		fields  []string
		spreads []string
	}
	fragments := map[string]fragDef{}
	type pendingOp struct {
		op      ParsedGraphQLOp
		spreads []string
	}
	var pending []pendingOp

	for {
		tok, err := lx.nextToken()
		if err != nil {
			return nil, err
		}
		if tok == "" {
			break
		}
		switch tok {
		case "{":
			fields, spreads, err := parseSelectionSet(lx)
			if err != nil {
				return nil, err
			}
			pending = append(pending, pendingOp{
				op:      ParsedGraphQLOp{Type: "query", Fields: fields},
				spreads: spreads,
			})
		case "query", "mutation", "subscription":
			opType := tok
			name := ""
			next, err := lx.nextToken()
			if err != nil {
				return nil, err
			}
			if isGQLIdent(next) {
				name = next
				next, err = lx.nextToken()
				if err != nil {
					return nil, err
				}
			}
			if next == "(" {
				if err := lx.skipBalanced("(", ")"); err != nil {
					return nil, err
				}
				next, err = lx.nextToken()
				if err != nil {
					return nil, err
				}
			}
			for next == "@" {
				if _, err := lx.nextToken(); err != nil {
					return nil, err
				}
				next, err = lx.nextToken()
				if err != nil {
					return nil, err
				}
				if next == "(" {
					if err := lx.skipBalanced("(", ")"); err != nil {
						return nil, err
					}
					next, err = lx.nextToken()
					if err != nil {
						return nil, err
					}
				}
			}
			if next != "{" {
				return nil, fmt.Errorf("expected '{' for %s, got %q", opType, next)
			}
			fields, spreads, err := parseSelectionSet(lx)
			if err != nil {
				return nil, err
			}
			pending = append(pending, pendingOp{
				op:      ParsedGraphQLOp{Type: opType, Name: name, Fields: fields},
				spreads: spreads,
			})
		case "fragment":
			fragName, err := lx.nextToken()
			if err != nil || !isGQLIdent(fragName) || fragName == "on" {
				return nil, errors.New("invalid fragment name")
			}
			onKw, err := lx.nextToken()
			if err != nil || onKw != "on" {
				return nil, errors.New("expected 'on' in fragment definition")
			}
			typeCond, err := lx.nextToken()
			if err != nil || !isGQLIdent(typeCond) {
				return nil, errors.New("expected type condition in fragment")
			}
			next, err := lx.nextToken()
			if err != nil {
				return nil, err
			}
			for next == "@" {
				if _, err := lx.nextToken(); err != nil {
					return nil, err
				}
				next, err = lx.nextToken()
				if err != nil {
					return nil, err
				}
				if next == "(" {
					if err := lx.skipBalanced("(", ")"); err != nil {
						return nil, err
					}
					next, err = lx.nextToken()
					if err != nil {
						return nil, err
					}
				}
			}
			if next != "{" {
				return nil, errors.New("expected '{' in fragment")
			}
			if _, dup := fragments[fragName]; dup {
				return nil, fmt.Errorf("duplicate fragment %q", fragName)
			}
			fields, subSpreads, err := parseSelectionSet(lx)
			if err != nil {
				return nil, err
			}
			fragments[fragName] = fragDef{fields: fields, spreads: subSpreads}
		default:
			return nil, fmt.Errorf("unsupported GraphQL top-level token %q", tok)
		}
	}

	var collectFrag func(name string, stack map[string]bool) ([]string, error)
	collectFrag = func(name string, stack map[string]bool) ([]string, error) {
		fd, ok := fragments[name]
		if !ok {
			return nil, fmt.Errorf("unknown fragment %q", name)
		}
		if stack[name] {
			return nil, fmt.Errorf("cyclic fragment %q", name)
		}
		stack[name] = true
		defer delete(stack, name)
		out := append([]string(nil), fd.fields...)
		for _, sub := range fd.spreads {
			subFields, err := collectFrag(sub, stack)
			if err != nil {
				return nil, err
			}
			out = append(out, subFields...)
		}
		return out, nil
	}

	for _, p := range pending {
		fields := append([]string(nil), p.op.Fields...)
		for _, sp := range p.spreads {
			subFields, err := collectFrag(sp, map[string]bool{})
			if err != nil {
				return nil, err
			}
			fields = append(fields, subFields...)
		}
		p.op.Fields = uniqueStrings(fields)
		ops = append(ops, p.op)
	}
	return ops, nil
}

func parseSelectionSet(lx *gqlLexer) (fields []string, spreads []string, err error) {
	for {
		tok, err := lx.nextToken()
		if err != nil {
			return nil, nil, err
		}
		if tok == "" {
			return nil, nil, errors.New("unclosed selection set")
		}
		if tok == "}" {
			return uniqueStrings(fields), uniqueStrings(spreads), nil
		}
		if tok == "..." {
			next, err := lx.nextToken()
			if err != nil {
				return nil, nil, err
			}
			// Inline fragment: ... on Type { ... } or ... @dir { ... } or ... { ... }
			if next == "on" {
				if _, err := lx.nextToken(); err != nil {
					return nil, nil, err
				}
				next, err = lx.nextToken()
				if err != nil {
					return nil, nil, err
				}
			}
			if next == "@" || next == "{" {
				for next == "@" {
					if _, err := lx.nextToken(); err != nil {
						return nil, nil, err
					}
					next, err = lx.nextToken()
					if err != nil {
						return nil, nil, err
					}
					if next == "(" {
						if err := lx.skipBalanced("(", ")"); err != nil {
							return nil, nil, err
						}
						next, err = lx.nextToken()
						if err != nil {
							return nil, nil, err
						}
					}
				}
				if next != "{" {
					return nil, nil, errors.New("expected '{' in inline fragment")
				}
				subF, subS, err := parseSelectionSet(lx)
				if err != nil {
					return nil, nil, err
				}
				fields = append(fields, subF...)
				spreads = append(spreads, subS...)
				continue
			}
			if !isGQLIdent(next) {
				return nil, nil, errors.New("invalid fragment spread")
			}
			spreads = append(spreads, next)
			continue
		}
		if !isGQLIdent(tok) {
			return nil, nil, fmt.Errorf("unexpected token %q in selection set", tok)
		}
		fieldName := tok
		saveIdx := lx.i
		peek, err := lx.nextToken()
		if err != nil {
			return nil, nil, err
		}
		if peek == ":" {
			// Alias: aliasName: realFieldName
			realName, err := lx.nextToken()
			if err != nil || !isGQLIdent(realName) {
				return nil, nil, errors.New("expected field name after alias ':'")
			}
			fieldName = realName
			saveIdx = lx.i
			peek, err = lx.nextToken()
			if err != nil {
				return nil, nil, err
			}
		}
		fields = append(fields, fieldName)
		if peek == "(" {
			if err := lx.skipBalanced("(", ")"); err != nil {
				return nil, nil, err
			}
			saveIdx = lx.i
			peek, err = lx.nextToken()
			if err != nil {
				return nil, nil, err
			}
		}
		for peek == "@" {
			if _, err := lx.nextToken(); err != nil {
				return nil, nil, err
			}
			saveIdx = lx.i
			peek, err = lx.nextToken()
			if err != nil {
				return nil, nil, err
			}
			if peek == "(" {
				if err := lx.skipBalanced("(", ")"); err != nil {
					return nil, nil, err
				}
				saveIdx = lx.i
				peek, err = lx.nextToken()
				if err != nil {
					return nil, nil, err
				}
			}
		}
		if peek == "{" {
			if err := lx.skipBalanced("{", "}"); err != nil {
				return nil, nil, err
			}
			continue
		}
		// Put back the peeked token for the outer loop.
		lx.i = saveIdx
	}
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

func uniqueStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	var out []string
	for _, s := range in {
		found := false
		for _, cur := range out {
			if cur == s {
				found = true
				break
			}
		}
		if !found {
			out = append(out, s)
		}
	}
	return out
}
