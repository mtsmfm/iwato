package rent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	modal "github.com/modal-labs/modal-client/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"iwato/internal/worker"
)

// Modal rents sandboxes (https://modal.com/docs/guide/sandbox), which are kinds
// of machines made of the CPUs and the memory asked for. One ends with its
// program, and after modalLongest. Nothing in it reaches out from its start on:
// its image is built with the tools before (ADR 0061).
type Modal struct{ id, secret string }

// NewModal takes a token as ID:SECRET.
func NewModal(key string) *Modal {
	id, secret, _ := strings.Cut(key, ":")
	return &Modal{id, secret}
}

// The prices (https://modal.com/pricing, 2027-01-02): no API tells them, nor
// what a sandbox costs.
const (
	modalCore = 3 * 0.0000131 * 3600 // of a CPU an hour, at a sandbox's three times the price
	modalGiB  = 3 * 0.00000222 * 3600

	modalCores  = 64 // the most
	modalMemory = 336
	modalDisk   = 512

	modalApp     = "iwato-workers"
	modalLongest = 24 * time.Hour // no sandbox lives longer
	modalBuild   = 50 * time.Second
	modalWait    = 20 * time.Second // for a GPU that is free
)

var modalGPUs = []struct {
	id, name string
	memory   int
	second   float64 // its price
	most     int
}{
	{"T4", "Tesla T4", 16, 0.000150, 8},
	{"L4", "L4", 24, 0.000206, 8},
	{"A10", "A10", 24, 0.000275, 4},
	{"L40S", "L40S", 48, 0.000553, 8},
	{"A100-40GB", "A100 40GB", 40, 0.000608, 8},
	{"A100-80GB", "A100 80GB", 80, 0.000747, 8},
	{"RTX-PRO-6000", "RTX PRO 6000", 96, 0.000942, 8},
	{"H100", "H100 SXM", 80, 0.001192, 8},
	{"H200", "H200 SXM", 141, 0.001386, 8},
	{"B200", "B200", 180, 0.002081, 8},
	{"B300", "B300", 288, 0.002497, 8},
}

// Offers asks nobody: Modal tells neither stock nor place. Its GPUs may be
// taken away at any time, so they are only for who takes that.
func (m *Modal) Offers(_ context.Context, n Need) ([]Offer, error) {
	disk := n.disk()
	if disk > modalDisk || n.For+Grace > modalLongest {
		return nil, nil
	}
	o := Offer{Kind: true, DiskGiB: disk, Known: Known{Tier: ModalVM, Hours: int(modalLongest.Hours())}}
	offer := func(cores, memory int, gpus float64) Offer {
		cores, memory = max(cores, n.CPUs), max(memory, n.MemoryGiB)
		o.CPUs, o.MemoryGiB, o.Rate = cores, memory, Dollars(float64(cores)*modalCore+float64(memory)*modalGiB+gpus)
		return o
	}
	if n.CPUs > modalCores || n.MemoryGiB > modalMemory {
		return nil, nil
	}
	if !n.WantsGPU() {
		return cheapest(n, []Offer{offer(2, 4, 0)}), nil
	}
	var out []Offer
	count := max(n.GPUs, 1)
	for _, g := range modalGPUs {
		if n.Interruptible && count <= g.most && g.memory >= n.GPUMemory && isModel(g.name, n.GPUModel) {
			o.ID, o.GPUs, o.GPUMemory, o.GPUModel, o.Interruptible, o.Closed, o.Known.Tier = g.id, count, g.memory, g.name, true, true, ModalGVisor
			out = append(out, offer(2, 16, g.second*3600*float64(count)))
		}
	}
	return cheapest(n, out), nil
}

// ownSettings keeps the SDK off the settings of the owner's own Modal tools:
// with another environment, the machines rented before would not be listed.
var ownSettings = sync.OnceFunc(func() {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "MODAL_") {
			os.Unsetenv(name)
		}
	}
})

// empty is for a field whose type has no name outside its package.
func empty[T any](p **T) { *p = new(T) }

// with runs f with a connection of its own.
func (m *Modal) with(ctx context.Context, f func(*modal.Client, *modal.App) error) error {
	ownSettings()
	p := &modal.ClientParams{TokenID: m.id, TokenSecret: m.secret, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	empty(&p.Config) // else ~/.modal.toml is read
	c, err := modal.NewClientWithOptions(p)
	if err != nil {
		return err
	}
	defer c.Close()
	app, err := c.Apps.FromName(ctx, modalApp, &modal.AppFromNameParams{CreateIfMissing: true})
	if err != nil {
		return modalRefused(err)
	}
	return f(c, app)
}

// ErrPreparing: no machine was asked for yet; the source makes its image first.
var ErrPreparing = errors.New("the source is preparing the image")

// ErrNoLonger: the source lets no machine live that long.
var ErrNoLonger = errors.New("the source ends its machines sooner")

// modalRefused tells a no from an unclear outcome.
func modalRefused(err error) error {
	code := map[codes.Code]int{codes.Unauthenticated: http.StatusUnauthorized, codes.PermissionDenied: http.StatusForbidden, codes.NotFound: http.StatusNotFound,
		codes.InvalidArgument: http.StatusBadRequest, codes.FailedPrecondition: http.StatusBadRequest, codes.ResourceExhausted: http.StatusTooManyRequests}[status.Code(err)]
	if code == 0 {
		return err
	}
	return &Refused{Status: code, Text: status.Convert(err).Message()}
}

func (m *Modal) Rent(ctx context.Context, o Order) (id string, err error) {
	asked := false
	err = m.with(ctx, func(c *modal.Client, app *modal.App) error {
		// Modal goes on with it when nobody waits, and keeps it.
		building, cancel := context.WithTimeout(ctx, modalBuild)
		defer cancel()
		image, err := c.Images.FromRegistry(o.Image, nil).DockerfileCommands([]string{"RUN " + worker.Tools, "ENV IWATO_TOOLS=1"}, nil).Build(building, app, nil)
		if building.Err() != nil {
			return ErrPreparing
		}
		if err != nil {
			return fmt.Errorf("the image: %w", err)
		}
		cores := float64(o.Offer.CPUs) // Modal calls a CPU a core
		p := &modal.SandboxCreateParams{
			Name: o.Tag, Tags: map[string]string{"iwato": o.Tag[:strings.LastIndex(o.Tag, "-")+1], "rental": o.Tag, "ends": time.Now().Add(modalLongest).UTC().Format(time.RFC3339)},
			Command: o.Args, Env: o.Env, Timeout: modalLongest, UnencryptedPorts: []int{int(o.Port)},
			CPU: cores, CPULimit: cores, MemoryMiB: o.Offer.MemoryGiB << 10, MemoryLimitMiB: o.Offer.MemoryGiB << 10,
			OutboundPolicy: &modal.OutboundPolicy{Routes: []modal.OutboundRoute{modal.OutboundRouteAny{Redirect: modal.OutboundBlock{}}}},
			Runtime:        modal.SandboxRuntimeVM,
		}
		creating := ctx
		if o.Offer.GPUs > 0 {
			p.Runtime, p.GPU = modal.SandboxRuntimeGVisor, fmt.Sprintf("%s:%d", o.Offer.ID, o.Offer.GPUs)
			var cancel context.CancelFunc
			creating, cancel = context.WithTimeout(ctx, modalWait)
			defer cancel()
		}
		asked = true
		sb, err := c.Sandboxes.Create(creating, app, image, p)
		if err != nil && creating.Err() != nil && ctx.Err() == nil {
			// The SDK ends what still waits for a GPU.
			return &Refused{Status: http.StatusServiceUnavailable, Text: "no GPU was free in time"}
		}
		if err != nil {
			return modalRefused(err)
		}
		id = sb.SandboxID
		return nil
	})
	if no := (*Refused)(nil); err != nil && !asked && !errors.Is(err, ErrPreparing) && !errors.As(err, &no) {
		err = &Refused{Status: http.StatusServiceUnavailable, Text: err.Error()}
	}
	return id, err
}

func (m *Modal) List(ctx context.Context, prefix string) (out []Machine, err error) {
	err = m.with(ctx, func(c *modal.Client, app *modal.App) error {
		all, err := c.Sandboxes.List(ctx, &modal.SandboxListParams{AppID: app.AppID, Tags: map[string]string{"iwato": prefix}})
		if err != nil {
			return modalRefused(err)
		}
		for sb, err := range all {
			if err != nil {
				return modalRefused(err)
			}
			tags, err := sb.GetTags(ctx, nil)
			if err != nil {
				return modalRefused(err)
			}
			one := Machine{ID: sb.SandboxID, Tag: tags["rental"], State: Preparing}
			if t, err := sb.Tunnels(ctx, 5*time.Second, nil); err == nil {
				for _, t := range t {
					one.State, one.Address = Running, relay(ctx, t.UnencryptedHost, t.UnencryptedPort)
				}
			}
			out = append(out, one)
		}
		return nil
	})
	return out, err
}

// relay is the address of a tunnel's host: always the same one of several.
func relay(ctx context.Context, host string, port int) netip.AddrPort {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return netip.AddrPort{}
	}
	return address(slices.MinFunc(ips, netip.Addr.Compare).String(), uint16(port))
}

// Keep refuses what is past the sandbox's own end, which cannot be moved.
func (m *Modal) Keep(ctx context.Context, id string, until time.Time) error {
	return m.with(ctx, func(c *modal.Client, _ *modal.App) error {
		sb, err := c.Sandboxes.FromID(ctx, id, nil)
		if err != nil {
			return modalRefused(err)
		}
		tags, err := sb.GetTags(ctx, nil)
		if err != nil {
			return modalRefused(err)
		}
		if ends, err := time.Parse(time.RFC3339, tags["ends"]); err != nil || until.After(ends) {
			return ErrNoLonger
		}
		return nil
	})
}

func (m *Modal) End(ctx context.Context, id string) error {
	return m.with(ctx, func(c *modal.Client, _ *modal.App) error {
		sb, err := c.Sandboxes.FromID(ctx, id, nil)
		if err == nil {
			_, err = sb.Terminate(ctx, nil)
		}
		if err = modalRefused(err); err == nil || gone(err) || errors.As(err, &modal.NotFoundError{}) {
			return nil
		}
		return err
	})
}
