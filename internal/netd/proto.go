// Package netd is iwato-netd (ADR 0052), the container that carries every
// sandbox's outbound connections, and what Iwato says to it.
package netd

import (
	"net/netip"
	"time"

	"iwato/internal/policy"
)

// State is everything Iwato tells netd. It is replaced as a whole.
type State struct {
	Sandboxes []SandboxState `json:"sandboxes"`
	// Forbidden are addresses no sandbox reaches whatever its policy: Iwato's own.
	Forbidden []netip.AddrPort `json:"forbidden,omitempty"`
	// HandleKey is what policy.DeriveHandle makes the sandboxes' handles with.
	HandleKey []byte `json:"handle_key,omitempty"`
}

// AttachmentState is a policy.Attachment.
type AttachmentState struct {
	ID          string                     `json:"id"`
	Provider    string                     `json:"provider"`
	Credentials []policy.ProfileCredential `json:"credentials"`
	Secrets     map[string]string          `json:"secrets"`          // by the credential's name
	Grants      map[string]string          `json:"grants,omitempty"` // the IDs of the grants whose access tokens the others are
}

type SandboxState struct {
	ID       string                 `json:"id"`
	Secret   string                 `json:"secret"`
	Revision uint64                 `json:"revision"` // of the policy
	Rules    map[string]policy.Rule `json:"rules"`
	// PolicyYAML is the policy as the sandbox's agents read it.
	PolicyYAML string `json:"policy_yaml,omitempty"`
	// The CA of sandboxinit.Config and its key, in PEM. Without them nothing is
	// inspected, and what needs to be is refused.
	CA    string `json:"ca,omitempty"`
	CAKey string `json:"ca_key,omitempty"`

	Attachments []AttachmentState `json:"attachments,omitempty"`
	Workers     []WorkerState     `json:"workers,omitempty"`
	// WorkerView: nil without a budget.
	WorkerView *WorkerView `json:"worker_view,omitempty"`
}

// Request and Answer are what Iwato and netd exchange over an `iwato-netd
// admin` exec: JSON values, an answer to each request in order. A request asks
// for one thing at most.
type Request struct {
	// Unlock is the 32-byte key of netd's files, always the same one. netd does
	// nothing before it has it, and keeps it in memory only. When it does not
	// open them, Iwato starts netd over with an empty volume.
	Unlock  []byte    `json:"unlock,omitempty"`
	Set     *State    `json:"set,omitempty"`
	Grant   *Grant    `json:"grant,omitempty"`   // to keep refreshed from now on
	Refresh string    `json:"refresh,omitempty"` // the ID of one to refresh at once
	Forget  string    `json:"forget,omitempty"`  // the ID of one to delete
	Asked   string    `json:"asked,omitempty"`   // the ID of the sandbox whose proposals to answer
	Decide  *Decision `json:"decide,omitempty"`
	// Desk asks what the agents want of the workers, Done answers one of them.
	Desk bool        `json:"desk,omitempty"`
	Done *WorkerDone `json:"done,omitempty"`
}

type Answer struct {
	Error string `json:"error,omitempty"`
	// Locked: this netd waits for Unlock.
	Locked bool `json:"locked,omitempty"`
	// Stopping: it was told to end, and takes no new connections.
	Stopping bool `json:"stopping,omitempty"`
	// WrongKey: the one sent does not open the files.
	WrongKey bool `json:"wrong_key,omitempty"`
	// Dropped are the parts of each sandbox's policy that are not supported.
	Dropped     map[string][]policy.Dropped `json:"dropped,omitempty"`
	Connections map[string]int              `json:"connections"` // open, by sandbox
	// Workers tells which are connected, by sandbox and name.
	Workers map[string]map[string]bool `json:"workers,omitempty"`
	// Carried are the bytes to and from those with a limit, by CarriedKey, also
	// of some that are gone. CarriedError: they are not known.
	Carried      map[string]int64       `json:"carried,omitempty"`
	CarriedError string                 `json:"carried_error,omitempty"`
	Desk         map[string][]WorkerAsk `json:"desk,omitempty"` // by sandbox
	Grants       map[string]GrantStatus `json:"grants,omitempty"`
	// Waiting are the proposals the owner has not decided, by sandbox, and
	// Proposals and Blocked those of the sandbox asked for.
	Waiting   map[string]int `json:"waiting,omitempty"`
	Proposals []Proposal     `json:"proposals,omitempty"`
	Blocked   []Blocked      `json:"blocked,omitempty"`
	// KeepsGrants: this netd takes Grant, Refresh, Forget and Decide, and new
	// proposals. A new one does once
	// the one before it was told to stop.
	KeepsGrants bool `json:"keeps_grants"`
}

// Grant is an OAuth authorization that netd keeps refreshed. Iwato hands it
// over once, with an ID it uses for no other, and keeps no copy.
type Grant struct {
	ID           string            `json:"id"`
	TokenURL     string            `json:"token_url"`
	ClientID     string            `json:"client_id"`
	ClientSecret string            `json:"client_secret,omitempty"`
	BasicAuth    bool              `json:"basic_auth,omitempty"` // client_secret_basic, not client_secret_post
	Form         map[string]string `json:"form,omitempty"`       // more of the request, such as resource

	RefreshToken  string    `json:"refresh_token"`
	AccessToken   string    `json:"access_token"`
	ExpiresAt     time.Time `json:"expires_at"`
	RefreshBefore int       `json:"refresh_before,omitempty"` // seconds
	MaxLifetime   int       `json:"max_lifetime,omitempty"`   // seconds
}

// GrantStatus is a grant's state without its values.
type GrantStatus struct {
	ExpiresAt   time.Time `json:"expires_at"`
	RefreshedAt time.Time `json:"refreshed_at"`
	RetryAt     time.Time `json:"retry_at"`
	Failure     string    `json:"failure,omitempty"` // of the last try
	Failures    int       `json:"failures,omitempty"`
	Reauthorize bool      `json:"reauthorize,omitempty"` // the server takes the grant no more
}

const (
	pending  = "pending"
	approved = "approved"
	rejected = "rejected"
)

// Proposal is a rule an agent asks the owner for. It does not change but for
// the decision.
type Proposal struct {
	ID        string      `json:"id"`
	Intent    string      `json:"intent"`
	Name      string      `json:"name"`
	Rule      policy.Rule `json:"rule"`
	CreatedAt time.Time   `json:"created_at"`

	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"` // the owner's, for the agent
	DecidedAt time.Time `json:"decided_at"`
}

// Decision is the owner's. The rule of an approved proposal has to be in the
// state sent before: the agent tries again at once.
type Decision struct {
	Sandbox string `json:"sandbox"`
	ID      string `json:"id"`
	Approve bool   `json:"approve,omitempty"`
	Name    string `json:"name,omitempty"` // of the approved rule in the policy, when it is another
	// Undo puts an approved proposal back to waiting. Its rule has to be gone from
	// the state sent before.
	Undo bool `json:"undo,omitempty"`
	// Forget drops an approved proposal whose rule the owner took out.
	Forget bool   `json:"forget,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Blocked is what the policy refused, counted until netd ends.
type Blocked struct {
	Host   string    `json:"host"`
	Port   uint16    `json:"port"`
	Method string    `json:"method,omitempty"` // of an inspected request, without its query
	Path   string    `json:"path,omitempty"`
	Reason string    `json:"reason"` // the last one
	Count  int       `json:"count"`
	First  time.Time `json:"first"`
	Last   time.Time `json:"last"`
}
