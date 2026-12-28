package policy

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// HandlePrefix begins every Iwato opaque credential handle. It intentionally
	// bears zero resemblance to OpenShell's placeholder literal so TestNoPlaceholderLiterals
	// and upstream conversation filters are never triggered.
	HandlePrefix = "iwato_cred_v1_"

	// MaxBodyCredentialRewriteBytes bounds opted-in JSON body rewriting
	// (matching Comfy Cloud's 256 KiB cap).
	MaxBodyCredentialRewriteBytes = 256 << 10
)

var (
	ErrCredentialForbidden = errors.New("credential handle is not permitted on this request")
	ErrCredentialMissing   = errors.New("credential has no usable value")
	ErrCredentialBodyLimit = errors.New("request body exceeds 256 KiB credential-rewrite limit")
)

// Attachment represents one provider attached to one sandbox, identified by a
// stable AttachmentID that survives sandbox restarts, container recreates, and
// OAuth token refreshes, rotating only on detach, account switch, clone, or
// cross-machine import (ADR 0052).
type Attachment struct {
	AttachmentID string
	Provider     string
	Profile      *Profile
	Secrets      map[string]string        // credential name -> current real secret value
	Live         map[string]func() string // the same for those that change
}

// DeriveHandle computes the deterministic opaque handle for (handleKey, attachmentID, credName)
// so restarts and OAuth refreshes keep the exact same handle string inside the sandbox.
func DeriveHandle(instanceKey []byte, attachmentID, credName string) string {
	mac := hmac.New(sha256.New, instanceKey)
	mac.Write([]byte(attachmentID))
	mac.Write([]byte{0})
	mac.Write([]byte(credName))
	sum := mac.Sum(nil)
	return HandlePrefix + hex.EncodeToString(sum[:20])
}

type handleRecord struct {
	handle       string
	provider     string
	attachmentID string
	credName     string
	secret       func() string
	headerName   string // lowercase HTTP header name
	queryParam   string
}

// CredentialTable indexes all active opaque handles for one sandbox and knows
// every declared authentication slot across attached profiles.
type CredentialTable struct {
	byHandle      map[string]handleRecord
	declaredHdrs  map[string]bool // lowercase header names declared by any attached profile
	declaredQuery map[string]bool
	attached      map[string]string // provider -> attachment ID
}

// Attached is the ID of provider's attachment, "" when it has none.
func (ct *CredentialTable) Attached(provider string) string {
	if ct == nil {
		return ""
	}
	return ct.attached[provider]
}

// BuildCredentialTable constructs a lookup table and returns the environment
// variable map (envVar -> opaque handle) to expose inside the sandbox.
func BuildCredentialTable(instanceKey []byte, attachments []Attachment) (*CredentialTable, map[string]string) {
	ct := &CredentialTable{
		byHandle:      map[string]handleRecord{},
		declaredHdrs:  map[string]bool{"authorization": true},
		declaredQuery: map[string]bool{},
		attached:      map[string]string{},
	}
	envMap := map[string]string{}

	for _, att := range attachments {
		if att.Profile == nil {
			continue
		}
		ct.attached[att.Provider] = att.AttachmentID
		for _, cred := range att.Profile.Credentials {
			h := DeriveHandle(instanceKey, att.AttachmentID, cred.Name)
			hdr := strings.ToLower(strings.TrimSpace(cred.HeaderName))
			if hdr == "" && cred.QueryParam == "" {
				hdr = "authorization"
			}
			if hdr != "" {
				ct.declaredHdrs[hdr] = true
			}
			if cred.QueryParam != "" {
				ct.declaredQuery[cred.QueryParam] = true
			}
			secret := att.Live[cred.Name]
			if secret == nil {
				value := att.Secrets[cred.Name]
				secret = func() string { return value }
			}
			ct.byHandle[h] = handleRecord{
				handle:       h,
				provider:     att.Provider,
				attachmentID: att.AttachmentID,
				credName:     cred.Name,
				secret:       secret,
				headerName:   hdr,
				queryParam:   cred.QueryParam,
			}
			for _, ev := range cred.EnvVars {
				if ev != "" {
					envMap[ev] = h
				}
			}
		}
	}
	return ct, envMap
}

// SubstituteRequest executes Stage 7 (slot-based credential substitution) on an
// outbound HTTP request AFTER L7 policy admission, post-DNS IP verification,
// and upstream TLS verification (ADR 0052):
//   - Handles outside declared slots (e.g. inside an LLM prompt body when
//     RequestBodyCredentialRewrite is false, or in undeclared headers) pass
//     through unchanged and never block the request.
//   - Handles inside a declared slot under CredentialModeForbidden, or belonging
//     to a provider other than dec.BoundProvider, or placed in the wrong slot
//     for their profile, return ErrCredentialForbidden (HTTP 403).
//   - Valid handles in their declared slot for dec.BoundProvider are replaced
//     with the current secret value.
func (ct *CredentialTable) SubstituteRequest(dec RequestDecision, headers http.Header, rawQuery string, body []byte) (newQuery string, newBody []byte, err error) {
	newQuery = rawQuery
	newBody = body
	if ct == nil || len(ct.byHandle) == 0 {
		return newQuery, newBody, nil
	}

	// resolve returns rec's secret when the decision and rec's slot take it.
	resolve := func(rec handleRecord, inSlot bool) (string, error) {
		switch {
		case dec.CredentialMode == CredentialModeForbidden:
			return "", fmt.Errorf("%w: anonymous route forbids provider %q handle", ErrCredentialForbidden, rec.provider)
		case dec.BoundProvider == "" || dec.BoundProvider != rec.provider:
			return "", fmt.Errorf("%w: handle for provider %q is not bound to this endpoint (bound=%q)", ErrCredentialForbidden, rec.provider, dec.BoundProvider)
		case !inSlot:
			return "", fmt.Errorf("%w: %s.%s is not declared for this slot", ErrCredentialForbidden, rec.provider, rec.credName)
		}
		secret := rec.secret()
		if secret == "" || strings.ContainsFunc(secret, unicode.IsControl) {
			return "", fmt.Errorf("%w: %s.%s", ErrCredentialMissing, rec.provider, rec.credName)
		}
		return secret, nil
	}

	// 1. Declared HTTP headers (Bearer, Basic base64("user:pass"), and custom headers).
	for hdrKey, vals := range headers {
		lowerKey := strings.ToLower(hdrKey)
		if !ct.declaredHdrs[lowerKey] {
			continue
		}
		for i, val := range vals {
			rewritten, rerr := ct.rewriteHeaderValue(lowerKey, val, resolve)
			if rerr != nil {
				return "", nil, rerr
			}
			vals[i] = rewritten
		}
	}

	// 2. Declared URL query parameters.
	if len(ct.declaredQuery) > 0 && rawQuery != "" && strings.Contains(rawQuery, HandlePrefix) {
		qvals, qerr := url.ParseQuery(rawQuery)
		if qerr == nil {
			changed := false
			for param := range ct.declaredQuery {
				pvals := qvals[param]
				for i, v := range pvals {
					if rec, ok := ct.byHandle[v]; ok {
						if pvals[i], err = resolve(rec, rec.queryParam == param); err != nil {
							return "", nil, err
						}
						changed = true
					}
				}
			}
			if changed {
				newQuery = qvals.Encode()
			}
		}
	}

	// 3. Opted-in JSON request body credential rewrite (e.g. Comfy Cloud POST /api/prompt).
	if dec.RequestBodyCredentialRewrite && len(body) > 0 {
		if len(body) > MaxBodyCredentialRewriteBytes {
			return "", nil, ErrCredentialBodyLimit
		}
		if bytes.Contains(body, []byte(HandlePrefix)) {
			rb, berr := ct.rewriteJSONBody(body, resolve)
			if berr != nil {
				return "", nil, berr
			}
			newBody = rb
		}
	}

	return newQuery, newBody, nil
}

// rewriteHeaderValue takes a handle as the whole value, after any scheme
// ("Bearer H", gh's "token H", fal's "Key H"), or as the user or password of
// Basic auth, which is how git sends a bearer token. As in OpenShell the slot is
// the header's name, not the scheme.
func (ct *CredentialTable) rewriteHeaderValue(lowerHeader, val string, resolve func(handleRecord, bool) (string, error)) (string, error) {
	trimmed := strings.TrimSpace(val)
	scheme, cred := "", trimmed
	if i := strings.IndexAny(trimmed, " \t"); i >= 0 {
		scheme, cred = trimmed[:i], strings.TrimSpace(trimmed[i:])
	}

	if strings.EqualFold(scheme, "basic") {
		decoded, err := decodeBasicBase64(cred)
		if err != nil {
			return val, nil
		}
		user, pass, _ := strings.Cut(decoded, ":")
		changed := false
		for _, part := range []*string{&user, &pass} {
			if rec, ok := ct.byHandle[*part]; ok {
				if *part, err = resolve(rec, rec.headerName == lowerHeader); err != nil {
					return "", err
				}
				changed = true
			}
		}
		if !changed {
			return val, nil
		}
		return scheme + " " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)), nil
	}

	rec, ok := ct.byHandle[cred]
	if !ok {
		return val, nil
	}
	secret, err := resolve(rec, rec.headerName == lowerHeader)
	if err != nil {
		return "", err
	}
	if scheme == "" {
		return secret, nil
	}
	return scheme + " " + secret, nil
}

func decodeBasicBase64(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(s)
		if err != nil {
			return "", err
		}
	}
	if !utf8.Valid(b) {
		return "", errors.New("non-UTF8 Basic auth")
	}
	return string(b), nil
}

func (ct *CredentialTable) rewriteJSONBody(body []byte, resolve func(handleRecord, bool) (string, error)) ([]byte, error) {
	if !utf8.Valid(body) {
		return body, nil
	}
	var root any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return body, nil
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return body, nil // more than one JSON value
	}
	changed := false
	var walk func(v any) (any, error)
	walk = func(v any) (any, error) {
		switch x := v.(type) {
		case string:
			if rec, ok := ct.byHandle[x]; ok {
				secret, err := resolve(rec, true)
				if err != nil {
					return nil, err
				}
				changed = true
				return secret, nil
			}
			return x, nil
		case map[string]any:
			for k, elem := range x {
				nv, err := walk(elem)
				if err != nil {
					return nil, err
				}
				x[k] = nv
			}
			return x, nil
		case []any:
			for i, elem := range x {
				nv, err := walk(elem)
				if err != nil {
					return nil, err
				}
				x[i] = nv
			}
			return x, nil
		default:
			return v, nil
		}
	}
	out, err := walk(root)
	if err != nil {
		return nil, err
	}
	if !changed {
		return body, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
